package controls

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const packManifest = `{"schema_version":"1","name":"acme/lenses","version":"1.0.0","lenses":[{"id":"perf"}]}`

func packBase(t *testing.T, body string) string {
	t.Helper()
	return baseRepo(t, map[string]string{
		".verdict/config.json":               `{"schema_version":"1"}`,
		".verdict/packs/acme/pack.json":      packManifest,
		".verdict/packs/acme/lenses/perf.md": body,
	})
}

//nolint:revive // the resolve/gate/tamper sequence reads as one scenario
func TestResolvePackTreeSnapshotsBase(t *testing.T) {
	base := packBase(t, "base body\n")
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	if got, want := snap.PackNames(), []string{"acme"}; len(got) != 1 || got[0] != want[0] {
		t.Fatalf("pack dirs = %v, want %v", got, want)
	}
	rel := ".verdict/packs/acme/lenses/perf.md"
	if got, ok := snap.ReadFile(rel); !ok || string(got) != "base body\n" {
		t.Fatalf("%s = %q (ok=%v), want base bytes", rel, got, ok)
	}
	if _, ref := Gate(".verdict/state/12", base); ref != nil {
		t.Fatalf("Gate: %v", ref)
	}
	snapshot := filepath.Join(snap.Dir, "packs", "acme", "lenses", "perf.md")
	if err := os.WriteFile(snapshot, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ref := Gate(".verdict/state/12", base); ref == nil || ref.Code != CodeStale {
		t.Fatalf("tampered pack Gate = %v, want controls-stale", ref)
	}
}

func TestResolvePackNamesSkipStrayFile(t *testing.T) {
	base := baseRepo(t, map[string]string{
		".verdict/config.json":               `{"schema_version":"1"}`,
		".verdict/packs/README.md":           "pack docs\n",
		".verdict/packs/acme/pack.json":      packManifest,
		".verdict/packs/acme/lenses/perf.md": "perf body\n",
	})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/15", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	if got, want := snap.PackNames(), []string{"acme"}; !slices.Equal(got, want) {
		t.Fatalf("pack dirs = %v, want %v", got, want)
	}
	if !snap.Has(".verdict/packs/README.md") {
		t.Error("the stray file is a control row and must stay snapshotted")
	}
}

func TestResolvePackNamesSkipStagingSiblings(t *testing.T) {
	base := baseRepo(t, map[string]string{
		".verdict/config.json":                          `{"schema_version":"1"}`,
		".verdict/packs/acme/pack.json":                 packManifest,
		".verdict/packs/acme/lenses/perf.md":            "perf body\n",
		".verdict/packs/.acme.tmp-crash/pack.json":      packManifest,
		".verdict/packs/.acme.old-crash/lenses/perf.md": "perf body\n",
	})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/16", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	if got, want := snap.PackNames(), []string{"acme"}; !slices.Equal(got, want) {
		t.Fatalf("pack dirs = %v, want %v", got, want)
	}
}

// colonPackBase commits one repo pack whose child directory name holds a
// colon, which Windows forbids as a filename: the base tree is built from git
// objects, so the fixture needs no such name on disk.
func colonPackBase(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	gitRun(t, "init", "-q")
	writeAll(t, map[string]string{".verdict/config.json": `{"schema_version":"1"}`, "manifest.json": packManifest})
	gitRun(t, "add", "-f", "-A")
	gitRun(t, "commit", "-qm", "base")
	blob := gitRun(t, "rev-parse", "HEAD:manifest.json")
	gitRunNoProtect(t, "update-index", "--add", "--cacheinfo", "100644,"+blob+",.verdict/packs/team:qa/pack.json")
	tree := gitRunNoProtect(t, "write-tree")
	return gitRun(t, "commit-tree", tree, "-p", gitRun(t, "rev-parse", "HEAD"), "-m", "colon pack")
}

func TestResolveWorktreePackEntryBudget(t *testing.T) {
	wide := map[string]string{}
	for i := range maxTreeEntries {
		wide[fmt.Sprintf("%s/acme/f%04d.md", PacksPrefix, i)] = ""
	}
	requireWorktreeRefusal(t, worktreeFiles(t, wide),
		"control .verdict/packs lists more than 1024 entries across its tree")
}

func TestResolveWorktreePackDepthBudget(t *testing.T) {
	segments := make([]string, 0, maxTreeDepth+1)
	for i := 1; i <= maxTreeDepth+1; i++ {
		segments = append(segments, fmt.Sprintf("d%d", i))
	}
	deep := PacksPrefix + "/" + strings.Join(segments, "/")
	requireWorktreeRefusal(t, worktreeFiles(t, map[string]string{deep + "/pack.json": ""}),
		"control .verdict/packs nests deeper than 8 directories")
}

func worktreeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, body := range files {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func requireWorktreeRefusal(t *testing.T, root, want string) {
	t.Helper()
	_, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: t.TempDir(), AllowHead: true, Root: root})
	if ref == nil || ref.Code != CodeTooLarge {
		t.Fatalf("worktree pack tree = %v, want controls-too-large", ref)
	}
	if !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to contain %q", ref.Message, want)
	}
}

func TestResolveRefusesDirectoryAtControlPath(t *testing.T) {
	base := baseRepo(t, map[string]string{
		".verdict/config.json/inner.json": `{"schema_version":"1"}`,
		".verdict/kb.jsonl":               `{"id":"rule"}` + "\n",
	})
	_, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/17", BaseSHA: base})
	if ref == nil || ref.Code != CodeUnavailable {
		t.Fatalf("directory at the config path = %v, want controls-unavailable", ref)
	}
	want := "control .verdict/config.json is not a regular file"
	if !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to contain %q", ref.Message, want)
	}
}

func TestResolveRefusesUnrepresentablePackPath(t *testing.T) {
	base := colonPackBase(t)
	_, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/16", BaseSHA: base})
	if ref == nil || ref.Code != CodeUnavailable {
		t.Fatalf("colon pack path = %v, want controls-unavailable", ref)
	}
	want := "control .verdict/packs/team:qa/pack.json is not a path the snapshot can carry"
	if !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to contain %q", ref.Message, want)
	}
}

func TestResolvePackTreeIgnoresHead(t *testing.T) {
	base := packBase(t, "base body\n")
	writeAll(t, map[string]string{".verdict/packs/acme/lenses/perf.md": "head body\n"})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/13", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	if got, ok := snap.ReadFile(".verdict/packs/acme/lenses/perf.md"); !ok || string(got) != "base body\n" {
		t.Fatalf("pack body = %q (ok=%v), want base bytes", got, ok)
	}
}

func TestResolvePackTreeWorktreeRefusesSymlink(t *testing.T) {
	base := packBase(t, "base body\n")
	target := filepath.Join(t.TempDir(), "outside.md")
	writeAll(t, map[string]string{target: "outside\n"})
	if err := os.Remove(filepath.Join(".verdict", "packs", "acme", "lenses", "perf.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(".verdict", "packs", "acme", "lenses", "perf.md")); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	_, ref := Resolve(t.Context(), cmdr, &Request{
		BundleDir: ".verdict/state/14", BaseSHA: base, AllowHead: true,
	})
	if ref == nil || ref.Code != CodeUnavailable {
		t.Fatalf("symlinked pack file = %v, want controls-unavailable", ref)
	}
}

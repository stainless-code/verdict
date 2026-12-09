package pack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

const builtinListManifest = `{"schema_version":"1","name":"verdict/builtin","version":"1.0.0","lenses":[{"id":"perf"},{"id":"test"}]}`

// listFixtures writes the org and repo layer packs and returns the repo root
// and the personal settings path.
func listFixtures(t *testing.T, repoExtraManifest string) (string, string) {
	t.Helper()
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "org-packs"), map[string]string{
		"pack.json": `{"schema_version":"1","name":"acme/org","version":"2.0.0",` +
			`"severity":{"security":"critical"},"lenses":[{"id":"security"}],` +
			`"rules":[{"id":"no-secrets","severity":"security","globs":["**/*.go"]}]}`,
		"lenses/security.md":  "security body\n",
		"rules/no-secrets.md": "never log a secret\n",
	})
	writeFixture(t, filepath.Join(root, ".verdict", "packs", "repo"), map[string]string{
		"pack.json": `{"schema_version":"1","name":"acme/repo","version":"0.1.0",` +
			repoExtraManifest +
			`"severity":{"style":"important"},"lenses":[{"id":"security"},{"id":"style"}],` +
			`"rules":[{"id":"repo-style","severity":"style","globs":["**/*.go"],"tools":["gofmt"]}]}`,
		"lenses/security.md":  "repo security body\n",
		"lenses/style.md":     "repo style body\n",
		"rules/repo-style.md": "run gofmt\n",
	})
	home := t.TempDir()
	settings := config.SettingsPath(home, "")
	writeJSON(t, settings, `{"packs":["org-packs"]}`)
	return root, settings
}

// listBuiltin is the embedded-layer fixture the list tests share.
func listBuiltin() fstest.MapFS {
	return fstest.MapFS{
		"packs/builtin/pack.json":      {Data: []byte(builtinListManifest)},
		"packs/builtin/lenses/perf.md": {Data: []byte("perf body\n")},
		"packs/builtin/lenses/test.md": {Data: []byte("test body\n")},
	}
}

// TestListThreeLayers pins the rows for a fixture with all three layers:
// names, versions, layers, sources, tree hashes, and declared ids.
func TestListThreeLayers(t *testing.T) {
	t.Parallel()
	root, settings := listFixtures(t, `"replace":["acme/org"],`)
	resp, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	want := []Entry{
		{
			Name: "verdict/builtin", Version: "1.0.0", Layer: "builtin", Source: "builtin",
			Hash:   "d1587acf8bf270b485702e00a32c2d41f322c042078a358fead5b783c05ffa46",
			Lenses: []string{"perf", "test"}, Rules: []string{},
		},
		{
			Name: "acme/org", Version: "2.0.0", Layer: "org", Source: "dir:org-packs",
			Hash:   "eb88c75d42456dfedbe79b87c9b5dfdf918ddc7a116e8940b28b9372a1061aa1",
			Lenses: []string{"security"}, Rules: []string{"no-secrets"},
		},
		{
			Name: "acme/repo", Version: "0.1.0", Layer: "repo", Source: ".verdict/packs/repo",
			Hash:   "ae6c1dde5272f074fb9c4c70c63da86019018a34497315fad9e25f35ddaa70a3",
			Lenses: []string{"security", "style"}, Rules: []string{"repo-style"},
		},
	}
	if len(resp.Data.Packs) != len(want) {
		t.Fatalf("rows = %d, want %d: %+v", len(resp.Data.Packs), len(want), resp.Data.Packs)
	}
	for i := range want {
		requirePackRow(t, i, &resp.Data.Packs[i], &want[i])
	}
	if got, want := resp.Human[0], "builtin  verdict/builtin@1.0.0  source=builtin  "+
		"sha256:d1587acf8bf2  lenses=perf,test  rules=-"; got != want {
		t.Errorf("human row = %q, want %q", got, want)
	}
}

// TestListReportsLockDrift proves the repo row's drift is null for a matching
// lock, pack-lock-drift for a changed hash, and pack-lock-missing with no lock.
//
//nolint:revive // the match, drift, and missing legs read as one block
func TestListReportsLockDrift(t *testing.T) {
	t.Parallel()
	root, settings := listFixtures(t, `"replace":["acme/org"],`)
	const repoHash = "ae6c1dde5272f074fb9c4c70c63da86019018a34497315fad9e25f35ddaa70a3"
	writeFixture(t, root, map[string]string{LockFile: `{"schema_version":"1","packs":[{` +
		`"name":"acme/repo","source":"dir:repo-packs","version":"0.1.0",` +
		`"hash":"` + repoHash + `","sig":"8173ff898f6e93caad0be4881981b27eefcdf7e1263aaec47d95957798c25735"}]}`})
	resp, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	repo := resp.Data.Packs[len(resp.Data.Packs)-1]
	if repo.Drift != nil {
		t.Fatalf("matching lock drift = %q, want nil", *repo.Drift)
	}
	if got := resp.Human[len(resp.Human)-1]; strings.Contains(got, "drift=") {
		t.Fatalf("matching human row = %q, want no drift suffix", got)
	}

	wrong := strings.Repeat("0", 64)
	sig := LockSig(&LockEntry{Name: "acme/repo", Source: "dir:repo-packs", Version: "0.1.0", Hash: wrong})
	writeFixture(t, root, map[string]string{LockFile: `{"schema_version":"1","packs":[{` +
		`"name":"acme/repo","source":"dir:repo-packs","version":"0.1.0",` +
		`"hash":"` + wrong + `","sig":"` + sig + `"}]}`})
	resp, ref = RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref != nil {
		t.Fatalf("drifted RunList: %s: %s", ref.Code, ref.Message)
	}
	if got := resp.Data.Packs[len(resp.Data.Packs)-1].Drift; got == nil || *got != CodeLockDrift {
		t.Fatalf("drifted row = %v, want %s", got, CodeLockDrift)
	}
	wantRow := "repo     acme/repo@0.1.0  source=.verdict/packs/repo  sha256:ae6c1dde5272  " +
		"lenses=security,style  rules=repo-style  drift=" + CodeLockDrift
	if got := resp.Human[len(resp.Human)-1]; got != wantRow {
		t.Fatalf("drifted human row = %q, want %q", got, wantRow)
	}

	if err := os.Remove(filepath.Join(root, filepath.FromSlash(LockFile))); err != nil {
		t.Fatal(err)
	}
	resp, ref = RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref != nil {
		t.Fatalf("unlocked RunList: %s: %s", ref.Code, ref.Message)
	}
	if got := resp.Data.Packs[len(resp.Data.Packs)-1].Drift; got == nil || *got != CodeLockMissing {
		t.Fatalf("unlocked row = %v, want %s", got, CodeLockMissing)
	}
}

// TestListReportsDriftOutsideLockedSlug proves a pack loaded from a
// non-canonical directory reports the drift CheckLock raises, even when its
// hash and sig match the lock row.
func TestListReportsDriftOutsideLockedSlug(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		".verdict/packs/custom/pack.json":      lockManifest,
		".verdict/packs/custom/lenses/perf.md": "perf body\n",
		LockFile:                               lockSourceBody("dir:src-packs/lenses"),
	})
	resp, ref := RunList(t.Context(), &Request{
		RepoRoot:     root,
		SettingsPath: "", List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	if len(resp.Data.Packs) != 1 {
		t.Fatalf("rows = %+v, want the custom row", resp.Data.Packs)
	}
	row := resp.Data.Packs[0]
	if row.Source != ".verdict/packs/custom" || row.Drift == nil || *row.Drift != CodeLockDrift {
		t.Fatalf("row = %+v, want the custom row with %s", row, CodeLockDrift)
	}
	want := "repo     acme/lenses@1.0.0  source=.verdict/packs/custom  sha256:" +
		"24e651328246  lenses=perf  rules=-  drift=" + CodeLockDrift
	if got := resp.Human; !slices.Equal(got, []string{want}) {
		t.Fatalf("human = %q, want %q", got, want)
	}
}

// TestListShowsLockRowWithoutPack proves a lock row whose vendored directory
// is gone still lists, with the same drift code fetch/post/record refuse.
func TestListShowsLockRowWithoutPack(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{LockFile: lockBody(lockHash, lockSigDir)})
	resp, ref := RunList(t.Context(), &Request{
		RepoRoot:     root,
		SettingsPath: "", List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	if len(resp.Data.Packs) != 1 {
		t.Fatalf("rows = %+v, want the missing lock row", resp.Data.Packs)
	}
	row := resp.Data.Packs[0]
	if row.Name != "acme/lenses" || row.Layer != "repo" || row.Source != "dir:src-packs/lenses" ||
		row.Hash != lockHash || row.Drift == nil || *row.Drift != CodeLockDrift {
		t.Fatalf("row = %+v, want the missing pack with %s", row, CodeLockDrift)
	}
	want := "repo     acme/lenses@1.0.0  source=dir:src-packs/lenses  sha256:" +
		"24e651328246  lenses=  rules=-  drift=" + CodeLockDrift
	if got := resp.Human; !slices.Equal(got, []string{want}) {
		t.Fatalf("human = %q, want %q", got, want)
	}
}

// TestListMasksDirURLSource proves a lock row whose dir: payload looks like a
// URL prints the fixed placeholder on both surfaces.
func TestListMasksDirURLSource(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		LockFile: lockSourceBody("dir:http://user:S3CRET@host/x"),
	})
	resp, ref := RunList(t.Context(), &Request{
		RepoRoot:     root,
		SettingsPath: "", List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	if len(resp.Data.Packs) != 1 {
		t.Fatalf("rows = %+v, want the missing lock row", resp.Data.Packs)
	}
	const wantSource = "<invalid source>"
	if got := resp.Data.Packs[0].Source; got != wantSource {
		t.Fatalf("source = %q, want %q", got, wantSource)
	}
	want := "repo     acme/lenses@1.0.0  source=" + wantSource + "  sha256:" +
		"24e651328246  lenses=  rules=-  drift=" + CodeLockDrift
	if got := resp.Human; !slices.Equal(got, []string{want}) {
		t.Fatalf("human = %q, want %q", got, want)
	}
}

// TestListWithoutRuntime proves a caller with no injected runtime reads as an
// absent built-in layer instead of dereferencing a nil Runtime.
func TestListWithoutRuntime(t *testing.T) {
	t.Parallel()
	resp, ref := RunList(t.Context(), &Request{
		RepoRoot:     t.TempDir(),
		SettingsPath: "", List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	if len(resp.Data.Packs) != 0 {
		t.Fatalf("packs = %v, want none", resp.Data.Packs)
	}
}

// TestListMissingOrgPathRefuses proves a personal settings path that carries
// no pack refuses typed instead of reading as an empty org layer.
func TestListMissingOrgPathRefuses(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	settings := config.SettingsPath(home, "")
	writeJSON(t, settings, `{"packs":["absent"]}`)
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: t.TempDir(),
		SettingsPath: settings, List: true,
	})
	if ref == nil || ref.Code != CodeBadPack {
		t.Fatalf("missing org path = %v, want bad-pack", ref)
	}
}

// TestListRefusesOrgEntryInsideRepoPacks proves a packs[] entry pointing into
// the repo layer refuses bad-pack and names the entry: that tree is read from
// the PR base, so listing it as the org layer would read head bytes.
func TestListRefusesOrgEntryInsideRepoPacks(t *testing.T) {
	t.Parallel()
	root, _ := listFixtures(t, "")
	home := t.TempDir()
	settings := config.SettingsPath(home, "")
	writeJSON(t, settings, `{"packs":[".verdict/packs/repo"]}`)
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref == nil || ref.Code != CodeBadPack {
		t.Fatalf("org entry inside repo packs = %v, want bad-pack", ref)
	}
	want := `org pack path ".verdict/packs/repo" is inside .verdict/packs`
	if !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to contain %q", ref.Message, want)
	}
}

// TestListRefusesReservedVerdictNamespaceFromLoadedLayers proves the loader
// path (org settings entry and repo pack tree) refuses a pack that names
// itself into verdict/, so pack list, check and review share the refusal.
func TestListRefusesReservedVerdictNamespaceFromLoadedLayers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ layer, dir, name string }{
		{layer: "org", dir: "org-packs", name: "verdict/go"},
		{layer: "repo", dir: filepath.Join(".verdict", "packs", "repo"), name: "verdict/repo"},
	} {
		t.Run(tc.layer, func(t *testing.T) {
			t.Parallel()
			root, settings := listFixtures(t, "")
			writeJSON(t, filepath.Join(root, tc.dir, "pack.json"),
				`{"schema_version":"1","name":"`+tc.name+`","version":"1.0.0","lenses":[{"id":"zz"}]}`)
			writeFixture(t, filepath.Join(root, tc.dir), map[string]string{"lenses/zz.md": "zz body\n"})
			_, ref := RunList(t.Context(), &Request{
				Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
				SettingsPath: settings, List: true,
			})
			if ref == nil || ref.Code != CodeBadPack {
				t.Fatalf("%s pack %q = %v, want bad-pack", tc.layer, tc.name, ref)
			}
			requireMessageHas(t, ref, tc.name, tc.layer+" pack", "rename it into your own namespace")
		})
	}
}

// TestListUndeclaredOverrideRefuses proves pack list surfaces the same
// pack-conflict fetch does.
func TestListUndeclaredOverrideRefuses(t *testing.T) {
	t.Parallel()
	root, settings := listFixtures(t, `"replace":["acme/org"],`)
	if err := os.WriteFile(filepath.Join(root, ".verdict", "packs", "repo", "pack.json"), []byte(
		`{"schema_version":"1","name":"acme/repo","version":"0.1.0","lenses":[{"id":"perf"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, ".verdict", "packs", "repo", "lenses", "security.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, ".verdict", "packs", "repo", "lenses", "style.md")); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, filepath.Join(root, ".verdict", "packs", "repo"), map[string]string{
		"lenses/perf.md": "repo perf\n",
	})
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref == nil || ref.Code != CodePackConflict {
		t.Fatalf("undeclared override = %v, want pack-conflict", ref)
	}
}

// TestListIgnoresStrayFileUnderRepoPacks proves a regular file beside the pack
// directories is not a pack root: the report warns once, names it, and still
// lists every directory pack.
func TestListIgnoresStrayFileUnderRepoPacks(t *testing.T) {
	t.Parallel()
	root, settings := listFixtures(t, `"replace":["acme/org"],`)
	writeFixture(t, root, map[string]string{".verdict/packs/README.md": "not a pack\n"})
	resp, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	wantWarnings := []string{".verdict/packs/README.md is not a pack directory — ignored"}
	if !slices.Equal(resp.Warnings, wantWarnings) {
		t.Fatalf("warnings = %q, want %q", resp.Warnings, wantWarnings)
	}
	if got, want := len(resp.Data.Packs), 3; got != want {
		t.Fatalf("rows = %d, want %d", got, want)
	}
}

// TestListIgnoresStagingSiblings proves a crashed re-add's dot-prefixed temp
// and backup trees are not read as pack roots.
func TestListIgnoresStagingSiblings(t *testing.T) {
	t.Parallel()
	root, settings := listFixtures(t, `"replace":["acme/org"],`)
	writeFixture(t, root, map[string]string{
		".verdict/packs/.lenses.tmp-crash/junk": "tmp\n",
		".verdict/packs/.lenses.old-crash/junk": "old\n",
	})
	resp, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref != nil {
		t.Fatalf("RunList: %s: %s", ref.Code, ref.Message)
	}
	if got, want := len(resp.Data.Packs), 3; got != want {
		t.Fatalf("rows = %d, want %d", got, want)
	}
	if len(resp.Warnings) != 0 {
		t.Fatalf("warnings = %q, want none for a staging sibling", resp.Warnings)
	}
}

// TestListRefusesSymlinkedPackRoot proves a symlink directly under the pack
// root refuses pack-unsafe-path instead of reading as an ignored non-pack:
// the controls read refuses a non-regular control file, so the list may not
// promise to ignore one.
func TestListRefusesSymlinkedPackRoot(t *testing.T) {
	t.Parallel()
	root, settings := listFixtures(t, `"replace":["acme/org"],`)
	link := filepath.Join(root, ".verdict", "packs", "linked")
	if err := os.Symlink(filepath.Join(root, ".verdict", "packs", "repo"), link); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref == nil || ref.Code != CodePackUnsafePath {
		t.Fatalf("symlinked pack root = %v, want pack-unsafe-path", ref)
	}
	if want := fmt.Sprintf("%q", link); !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to name %s", ref.Message, want)
	}
}

// TestListRefusesSymlinkedPacksRoot proves the pack root itself is Lstat'ed: a
// `.verdict/packs` symlink to a tree outside the repo refuses instead of
// listing packs the controls read would refuse.
func TestListRefusesSymlinkedPacksRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	writeFixture(t, filepath.Join(outside, "shared"), map[string]string{
		"pack.json": `{"schema_version":"1","name":"acme/shared","version":"1.0.0",` +
			`"lenses":[{"id":"perf"}]}`,
		"lenses/perf.md": "shared perf\n",
	})
	if err := os.MkdirAll(filepath.Join(root, ".verdict"), 0o755); err != nil {
		t.Fatal(err)
	}
	packs := filepath.Join(root, ".verdict", "packs")
	if err := os.Symlink(outside, packs); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: "", List: true,
	})
	if ref == nil || ref.Code != CodePackUnsafePath {
		t.Fatalf("symlinked packs root = %v, want pack-unsafe-path", ref)
	}
	if want := fmt.Sprintf("%q", packs); !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to name %s", ref.Message, want)
	}
}

// TestListRefusesFilePacksRoot proves a `.verdict/packs` that is a regular file
// refuses pack-unsafe-path naming the joined path, instead of reading as no
// repo packs.
func TestListRefusesFilePacksRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{".verdict/packs": "not a directory\n"})
	packs := filepath.Join(root, ".verdict", "packs")
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: "", List: true,
	})
	if ref == nil || ref.Code != CodePackUnsafePath {
		t.Fatalf("file packs root = %v, want pack-unsafe-path", ref)
	}
	if want := fmt.Sprintf("%q", packs); !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to name %s", ref.Message, want)
	}
}

// TestListRefusalCarriesScanWarnings proves a refusal found after a skipped
// stray file still carries that file's warning, so the operator sees both.
func TestListRefusalCarriesScanWarnings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{".verdict/packs/README.md": "not a pack\n"})
	if err := os.MkdirAll(filepath.Join(root, ".verdict", "packs", "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: "", List: true,
	})
	if ref == nil || ref.Code != CodeBadPack {
		t.Fatalf("packless repo dir = %v, want bad-pack", ref)
	}
	want := []string{".verdict/packs/README.md is not a pack directory — ignored"}
	if !slices.Equal(ref.Warnings, want) {
		t.Fatalf("refusal warnings = %q, want %q", ref.Warnings, want)
	}
}

// requirePackRow compares one list row with its literal expectation.
func requirePackRow(t *testing.T, i int, got, want *Entry) {
	t.Helper()
	if got.Name != want.Name || got.Version != want.Version || got.Layer != want.Layer ||
		got.Source != want.Source || got.Hash != want.Hash {
		t.Errorf("row %d = %+v, want %+v", i, got, want)
	}
	if !slices.Equal(got.Lenses, want.Lenses) {
		t.Errorf("row %d lenses = %v, want %v", i, got.Lenses, want.Lenses)
	}
	if !slices.Equal(got.Rules, want.Rules) {
		t.Errorf("row %d rules = %v, want %v", i, got.Rules, want.Rules)
	}
}

// TestListRefusesOversizedPackRoot proves the repo pack scan stops at the same
// 1024-entry budget the controls pack walk carries, instead of reading and
// keeping an unbounded directory.
func TestListRefusesOversizedPackRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	stray := map[string]string{}
	for i := range maxRepoPackEntries + 1 {
		stray[fmt.Sprintf(".verdict/packs/stray-%04d.md", i)] = "not a pack\n"
	}
	writeFixture(t, root, stray)
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: "", List: true,
	})
	if ref == nil || ref.Code != CodePackTooLarge {
		t.Fatalf("oversized pack root = %v, want pack-too-large", ref)
	}
	if want := ".verdict/packs holds more than 1024 entries"; !strings.Contains(ref.Message, want) {
		t.Fatalf("message = %q, want it to contain %q", ref.Message, want)
	}
}

// TestPackRootScanChecksContext proves the pack-root scan stops when the
// caller cancels, instead of listing the whole directory first.
func TestPackRootScanChecksContext(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFixture(t, root, map[string]string{".verdict/packs/acme/pack.json": "{}\n"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	entries, ref := readPackRoot(ctx, filepath.Join(root, ".verdict", "packs"))
	if ref == nil || ref.Code != canceledCode {
		t.Fatalf("canceled scan = %v (entries %d), want canceled", ref, len(entries))
	}
}

// writeFixture writes a map of slash-relative files under dir.
func writeFixture(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(testenv.MaybeFindingsReview(path, body)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// writeJSON writes one fixture file, creating parents.
func writeJSON(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(testenv.MaybeFindingsReview(path, body)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestListRefusesLockRowInReservedVerdictNamespace proves a hand-written lock
// row cannot carry a verdict/ name past pack list.
func TestListRefusesLockRowInReservedVerdictNamespace(t *testing.T) {
	t.Parallel()
	root, settings := listFixtures(t, `"replace":["acme/org"],`)
	writeJSON(t, filepath.Join(root, LockFile),
		`{"schema_version":"1","packs":[{"name":"verdict/go","source":"dir:x","version":"1.0.0","hash":"`+
			lockHash+`","sig":"`+lockSigDir+`"}]}`)
	_, ref := RunList(t.Context(), &Request{
		Runtime: &core.Runtime{PackFS: listBuiltin()}, RepoRoot: root,
		SettingsPath: settings, List: true,
	})
	if ref == nil || ref.Code != CodeBadPack || !ref.ReservedNamespace {
		t.Fatalf("lock row verdict/go = %v, want bad-pack with the reserved-namespace marker", ref)
	}
	requireMessageHas(t, ref, "verdict/go", LockFile, "delete this entry and .verdict/packs/go", "rename the pack into your own namespace")
}

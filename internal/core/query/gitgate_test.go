package query

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

const canarySig = "c0ffee0000000000000000000000000000000000"

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = testenv.Base(nil)
	cmd.WaitDelay = time.Minute
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitFixture(t *testing.T) string {
	t.Helper()
	dir, _ := fixture(t)
	git(t, dir, "init", "-q")
	return dir
}

func canaryTarget(t *testing.T, rel string) string {
	t.Helper()
	outside := t.TempDir()
	bundle := map[string]string{"PR.json": prDoc(), "findings.json": "[" + finding(canarySig, "open", "critical", "walked") + "]"}
	switch rel {
	case ".verdict":
		writeFiles(t, filepath.Join(outside, "state", "1234"), bundle)
		return outside
	case ".verdict/state":
		writeFiles(t, filepath.Join(outside, "1234"), bundle)
		return outside
	case ".verdict/state/1234":
		writeFiles(t, outside, bundle)
		return outside
	case ".verdict/state/1234/chunks":
		writeFiles(t, outside, map[string]string{"chunk-a.cost.json": `[{"models":[{"input_tokens":7}]}]`})
		return outside
	}
	writeFiles(t, outside, map[string]string{filepath.Base(rel): bundle["findings.json"]})
	return filepath.Join(outside, filepath.Base(rel))
}

func trackLink(t *testing.T, dir, rel, target string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, target, path)
	git(t, dir, "add", "-f", "--", filepath.FromSlash(rel))
}

func TestGitGateRefusesTrackedLinks(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks are unavailable in this Windows test environment")
	}
	for _, rel := range []string{
		".verdict", ".verdict/state", ".verdict/state/1234", ".verdict/state/1234/findings.json",
		".verdict/state/1234/threads.json", ".verdict/state/1234/chunks", ".verdict/overrides/x.md",
	} {
		t.Run(rel, func(t *testing.T) {
			t.Parallel()
			dir := gitFixture(t)
			trackLink(t, dir, rel, canaryTarget(t, rel))
			assertRootRefused(t, newLayer(dir), dir, rel)
		})
	}
}

func assertRootRefused(t *testing.T, layer *Layer, dir, rel string) {
	t.Helper()
	view, err := layer.Detail(context.Background(), RootID(mustAbs(t, dir)), "1234")
	var ref *core.RefusalError
	if view != nil || !errors.As(err, &ref) || ref.Code != "bad-config" || !strings.Contains(ref.Message, rel) {
		t.Fatalf("Detail = %v, %v; want bad-config naming %s", view, err, rel)
	}
	assertAggregatesRefused(t, layer)
	state := newWatchState(t.Context(), layer)
	if changes := append(state.Tick(), state.Sweep()...); len(changes) != 0 {
		t.Errorf("watcher on a refused root = %#v, want silence", changes)
	}
}

func assertAggregatesRefused(t *testing.T, layer *Layer) {
	t.Helper()
	for name, read := range map[string]func() (*View, error){
		"bundles":   func() (*View, error) { return layer.Bundles(context.Background(), "") },
		"cost":      func() (*View, error) { return layer.Cost(context.Background(), "model") },
		"precision": func() (*View, error) { return layer.Precision(context.Background(), "category") },
	} {
		got, err := read()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if raw := got.Data.MarshalCompact(); strings.Contains(raw, canarySig) || !strings.Contains(raw, "bad-config") {
			t.Errorf("%s view = %s, want a bad-config error row and no canary", name, raw)
		}
	}
}

func TestGitGateRefusesATrackedInRootLink(t *testing.T) {
	t.Parallel()
	dir := gitFixture(t)
	writeFiles(t, dir, map[string]string{"docs/findings.json": "[" + finding(canarySig, "open", "critical", "walked") + "]"})
	trackLink(t, dir, ".verdict/state/1234/findings.json", filepath.Join(dir, "docs", "findings.json"))
	assertRootRefused(t, newLayer(dir), dir, ".verdict/state/1234/findings.json")
}

func TestGitGateServesAnUntrackedLocalLink(t *testing.T) {
	t.Parallel()
	dir := gitFixture(t)
	writeFiles(t, dir, map[string]string{"docs/findings.json": "[" + finding(canarySig, "open", "critical", "walked") + "]"})
	link := filepath.Join(dir, ".verdict", "state", "1234", "findings.json")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join(dir, "docs", "findings.json"), link)
	view, err := newLayer(dir).Detail(context.Background(), RootID(mustAbs(t, dir)), "1234")
	if err != nil {
		t.Fatalf("Detail through an untracked local link = %v, want it served", err)
	}
	if !strings.Contains(view.Data.MarshalCompact(), canarySig) {
		t.Errorf("Detail did not serve the linked store")
	}
}

func TestBundleLookupNeverWalksARelayToTheRoot(t *testing.T) {
	t.Parallel()
	dir, _ := fixture(t)
	symlinkOrSkip(t, dir, filepath.Join(dir, ".verdict", "state", "1234", "relay"))
	writeFiles(t, dir, map[string]string{"node_modules/.keep": ""})
	symlinkOrSkip(t, t.TempDir(), filepath.Join(dir, "node_modules", "elsewhere"))
	var reads []string
	layer := New(Snapshot{Roots: []Root{{Path: dir}}, Runtime: &core.Runtime{Now: fixedNow}}, Options{
		Check: "critical", MaxBundles: 10, Stat: os.Stat,
		ReadDir: func(path string) ([]os.DirEntry, error) {
			reads = append(reads, path)
			return os.ReadDir(path)
		},
	})
	if _, err := layer.Detail(context.Background(), RootID(mustAbs(t, dir)), "1234"); err != nil {
		t.Fatalf("Detail with a relay link = %v, want it served", err)
	}
	store := filepath.Join(dir, ".verdict", "state")
	if i := slices.IndexFunc(reads, func(p string) bool { return !physicallyWithin(store, p) }); i >= 0 {
		t.Errorf("lookup read %s, outside the store", reads[i])
	}
}

func physicallyWithin(base, path string) bool {
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return false
	}
	realPath, err := filepath.EvalSymlinks(filepath.FromSlash(path))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realBase, realPath)
	return err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func TestGitGateServesARootBehindALinkedAncestor(t *testing.T) {
	t.Parallel()
	checkout := gitFixture(t)
	alias := filepath.Join(t.TempDir(), "alias")
	symlinkOrSkip(t, checkout, alias)
	if _, err := newLayer(alias).Detail(context.Background(), RootID(mustAbs(t, alias)), "1234"); err != nil {
		t.Fatalf("Detail through a linked ancestor = %v, want it served", err)
	}
}

func TestGitGateFailsClosedOnABrokenCheckout(t *testing.T) {
	t.Parallel()
	dir, _ := fixture(t)
	writeFiles(t, dir, map[string]string{".git": "gitdir: missing\n"})
	_, err := newLayer(dir).Detail(context.Background(), RootID(mustAbs(t, dir)), "1234")
	var ref *core.RefusalError
	if !errors.As(err, &ref) || ref.Code != "bad-config" || !strings.Contains(ref.Message, "git ") {
		t.Fatalf("Detail in a broken checkout = %v, want bad-config naming the git failure", err)
	}
}

func TestGitGateRefusesACaseVariantTrackedLink(t *testing.T) {
	t.Parallel()
	dir := gitFixture(t)
	if !caseInsensitive(t, dir) {
		t.Skip("this filesystem is case-sensitive: .Verdict and .verdict are different directories")
	}
	rel := ".Verdict/state/1234/findings.json"
	trackLink(t, dir, rel, canaryTarget(t, rel))
	assertRootRefused(t, newLayer(dir), dir, rel)
}

func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "case-probe")
	if err := os.WriteFile(probe, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "CASE-PROBE"))
	if rerr := os.Remove(probe); rerr != nil {
		t.Fatal(rerr)
	}
	return err == nil
}

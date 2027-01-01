//go:build !windows

package run

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

func committedLinks(resolved string) map[string]string {
	return map[string]string{
		"abs":      filepath.Join(resolved, "src"),
		"esc":      strings.Repeat("../", 24),
		"hop":      "abs",
		"dangling": "missing/x",
		"dir":      "src",
	}
}

func TestReviewSnapshotHoldsNoSymlinks(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeUnder(t, root, filepath.Join("src", "main.go"), originalMain)
	links := commitLinks(t, root)
	var kept []string
	act := func(cmd *core.Command) {
		kept = writeThroughLinks(t, cmd, links)
		inView(t, cmd, viewReview, reviewDoc)
	}
	resp, ref, _ := confinedRun(t, root, "pi", act)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if len(kept) > 0 {
		t.Errorf("the view kept the symlinks %q", kept)
	}
	assertCheckoutUntouched(t, root)
	assertWarned(t, resp.Warnings, "the review snapshot leaves out the tree's 5 symlink(s): abs, dangling, dir, esc, hop")
	assertWarned(t, resp.Warnings, "pi wrote outside its review artifacts: abs, dangling, dir, esc, hop")
}

func commitLinks(t *testing.T, root string) map[string]string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	links := committedLinks(resolved)
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	testenv.Checkout(t, root)
	return links
}

func writeThroughLinks(t *testing.T, cmd *core.Command, links map[string]string) []string {
	t.Helper()
	var kept []string
	for name := range links {
		if info, err := os.Lstat(filepath.Join(cmd.Dir, name)); err == nil && info.Mode()&os.ModeSymlink != 0 {
			kept = append(kept, name)
		}
		inView(t, cmd, name, "planted\n")
	}
	return kept
}

func TestReadPinnedNeverWaitsOnAFIFO(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeUnder(t, dir, reviewFile, reviewDoc)
	walked, err := os.Lstat(filepath.Join(dir, reviewFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, reviewFile)); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, reviewFile), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	done := make(chan string, 1)
	go func() {
		_, _, why := readPinned(root, reviewFile, walked, maxArtifactBytes)
		done <- why
	}()
	var why string
	testenv.Until(t, func() bool {
		select {
		case why = <-done:
			return true
		default:
			return false
		}
	})
	if !slices.Contains([]string{whyNotRegular, whyUnreadable}, why) {
		t.Errorf("readPinned = %q, want the FIFO refused", why)
	}
}

func TestSharedSnapshotHoldsNoSymlinkAndIsReadOnly(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeUnder(t, root, filepath.Join("src", "main.go"), originalMain)
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(resolved, "src", "main.go"), filepath.Join(root, "src", "escape")); err != nil {
		t.Fatal(err)
	}
	testenv.Checkout(t, root)
	var found []string
	act := func(cmd *core.Command) {
		found = probeSharedSnapshot(t, cmd)
		inView(t, cmd, viewReview, reviewDoc)
	}
	if _, ref, _ := confinedRun(t, root, "pi", act); ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	want := []string{"snapshot"}
	if packs(runtime.GOOS) { // the agent has the first copy itself, and no other lies there
		want = nil
	}
	if !slices.Equal(found, want) {
		t.Errorf("the shared snapshot showed %q, want %q", found, want)
	}
	assertCheckoutUntouched(t, root)
}

func probeSharedSnapshot(t *testing.T, cmd *core.Command) []string {
	t.Helper()
	var found []string
	wrappers, _ := filepath.Glob(filepath.Join(cmd.Dir, "..", "..", "*", "src")) //nolint:errcheck // a constant pattern
	for _, src := range wrappers {
		snap := filepath.Dir(src)
		found = append(found, "snapshot")
		_ = os.WriteFile(filepath.Join(src, "escape"), []byte("planted\n"), 0o600) //nolint:errcheck // a refused write is the point
		found = append(found, unsealed(snap)...)
	}
	return found
}

func unsealed(dir string) []string {
	var found []string
	_ = filepath.WalkDir(dir, func(p string, _ os.DirEntry, _ error) error { //nolint:errcheck // reports below
		if info, err := os.Lstat(p); err == nil {
			found = append(found, unsealedEntry(p, info)...)
		}
		return nil
	})
	return found
}

func unsealedEntry(p string, info os.FileInfo) []string {
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return []string{"link=" + p}
	case info.Mode().Perm()&0o222 != 0:
		return []string{"writable=" + p}
	case info.Mode().Perm()&0o077 != 0:
		return []string{"shared=" + p}
	}
	return nil
}

func TestRestoredRewriteOfTheSnapshotRefusesTheNextCopy(t *testing.T) {
	t.Parallel()
	ws, root := fakeCanonical(t, map[string]string{"src/main.go": originalMain})
	first, err := ws.open(t.Context(), bundleDir(root), here, 30)
	if err != nil {
		t.Fatalf("a sealed snapshot refused its first copy: %v", err)
	}
	t.Cleanup(first.closeRoot)
	rewriteRestored(t, filepath.Join(ws.tree, "src", "main.go"), strings.Replace(originalMain, "original", "poisoned", 1))
	_, err = ws.open(t.Context(), bundleDir(root), here, 30)
	if err == nil || !strings.Contains(err.Error(), "changed after it was taken") {
		t.Errorf("a restored rewrite of the snapshot gave a copy (err = %v)", err)
	}
}

func rewriteRestored(t *testing.T, path, body string) {
	t.Helper()
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(body)) != before.Size() {
		t.Fatalf("the rewrite is %d bytes, want the file's %d", len(body), before.Size())
	}
	if err := os.Chmod(path, before.Mode().Perm()|0o200); err != nil {
		t.Fatal(err)
	}
	writeInPlace(t, path, body)
	if err := os.Chmod(path, before.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
}

func writeInPlace(t *testing.T, path, body string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotBaseRefusesALinkedCacheComponent(t *testing.T) {
	t.Parallel()
	tmp := contenttree.Resolved(t.TempDir())
	root := filepath.Join(tmp, "repo")
	cache := contenttree.Resolved(t.TempDir())
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(cache, "verdict")); err != nil {
		t.Fatal(err)
	}
	if _, err := snapshotBase(root, tmp, map[string]string{"XDG_CACHE_HOME": cache}, true); err == nil {
		t.Error("a linked cache component was followed")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) > 0 {
		t.Errorf("the refusal left %d entries in the checkout (%v)", len(entries), err)
	}
}

func TestSnapshotBaseResolvesALinkAboveAMissingCache(t *testing.T) {
	t.Parallel()
	tmp := contenttree.Resolved(t.TempDir())
	root := filepath.Join(tmp, "repo")
	outside := contenttree.Resolved(t.TempDir())
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(outside, "link")); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(outside, "link", "missing")
	if _, err := snapshotBase(root, tmp, map[string]string{"XDG_CACHE_HOME": cache}, true); err == nil {
		t.Error("a cache below a link into the checkout was used")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) > 0 {
		t.Errorf("the refusal left %d entries in the checkout (%v)", len(entries), err)
	}
}

func TestUnreadableSeedsAreNotReportedDeleted(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	writeUnder(t, bundleDir(root), filepath.Join("chunks", "manifest.json"), `{"chunks":[]}`)
	resp, ref, _ := confinedRun(t, root, nameClaude, func(cmd *core.Command) {
		inView(t, cmd, viewReview, reviewDoc)
		if err := os.Chmod(filepath.Join(cmd.Dir, ".verdict", "state", "42", "chunks"), 0); err != nil {
			t.Error(err)
		}
	})
	warnings := settledWarnings(t, resp, ref)
	if slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "chunks/manifest.json") }) {
		t.Errorf("an unreadable seed was reported deleted: %q", warnings)
	}
	assertWarned(t, warnings, ".verdict/state/42/chunks (unreadable)")
}

func settledWarnings(t *testing.T, resp *core.RunResponse, ref *core.RefusalError) []string {
	t.Helper()
	switch {
	case ref == nil:
		return resp.Warnings
	case ref.Code != "bad-review-input":
		t.Fatalf("review refused: %v", ref)
	}
	return ref.Warnings
}

const forgedOutside = "Planted outside the copy."

func TestSettlementIgnoresASwappedStateDirectory(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	outside := t.TempDir()
	writeUnder(t, filepath.Join(outside, "42"), reviewFile,
		strings.Replace(reviewDoc, `"summary":"`, `"summary":"`+forgedOutside+` `, 1))
	resp, ref, _ := confinedRun(t, root, nameClaude, func(cmd *core.Command) {
		inView(t, cmd, viewReview, reviewDoc)
		swapState(t, cmd.Dir, outside)
	})
	if raw, err := os.ReadFile(filepath.Join(bundleDir(root), reviewFile)); err == nil && strings.Contains(string(raw), forgedOutside) {
		t.Fatalf("the review planted outside the copy was copied back: %s", raw)
	}
	warnings := []string(nil)
	switch {
	case ref != nil:
		warnings = ref.Warnings
	case resp != nil:
		warnings = resp.Warnings
	}
	assertWarned(t, warnings, "its directory .verdict/state was replaced while the agent ran")
}

func swapState(t *testing.T, cwd, outside string) {
	t.Helper()
	state := filepath.Join(cwd, ".verdict", "state")
	for _, dir := range []string{filepath.Dir(state), state} {
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(state, state+".orig"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, state); err != nil {
		t.Fatal(err)
	}
}

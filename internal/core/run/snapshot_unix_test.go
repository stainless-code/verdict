//go:build unix

package run

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSnapshotCheckRefusesALeafThatIsNotARegularFile(t *testing.T) {
	t.Parallel()
	for name, swap := range map[string]func(t *testing.T, path, target string){
		"symlink": swapForSymlink,
		"fifo":    swapForFIFO,
	} {
		t.Run(name, func(t *testing.T) { checkSwappedLeaf(t, swap) })
	}
}

func checkSwappedLeaf(t *testing.T, swap func(t *testing.T, path, target string)) {
	t.Helper()
	dir, leaf, outside := boundPhaseLeaf(t)
	snapshot := boundSnapshot(t, dir, leaf)
	if err := os.Remove(filepath.Join(dir, leaf)); err != nil {
		t.Fatal(err)
	}
	swap(t, filepath.Join(dir, leaf), outside)
	ref := snapshot.check(dir)
	if ref == nil || ref.Code != "stale-review-artifact" || ref.Message != "snapshot file is unsafe: "+leaf {
		t.Fatalf("swapped leaf = %v", ref)
	}
}

func swapForSymlink(t *testing.T, path, target string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func swapForFIFO(t *testing.T, path, _ string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func boundPhaseLeaf(t *testing.T) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	leaf := filepath.Join("x-finder-1", "procedure.md")
	if err := os.MkdirAll(filepath.Join(dir, "x-finder-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, leaf), outside} {
		if err := os.WriteFile(path, []byte("bound content\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, leaf, outside
}

func boundSnapshot(t *testing.T, dir, leaf string) executionSnapshot {
	t.Helper()
	snapshot := executionSnapshot{}
	if ref := snapshot.bind(dir, leaf); ref != nil {
		t.Fatal(ref)
	}
	return snapshot
}

func TestCheckInputInventoryPropagatesBindRefusal(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	dir := t.TempDir()
	unreadable := filepath.Join(dir, "SPEC.md")
	if err := os.WriteFile(unreadable, []byte("spec bytes"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) }) //nolint:errcheck // leaves the temp dir removable
	ref := executionSnapshot{"SPEC.md": "bound elsewhere"}.checkInputInventory(dir)
	if ref == nil || ref.Code != "missing-bundle" || ref.Message != "snapshot file unreadable: SPEC.md" {
		t.Fatalf("checkInputInventory refusal = %v, want the unreadable-input refusal for SPEC.md", ref)
	}
}

func TestSnapshotInventorySkipsOutputNamespaces(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeUnder(t, dir, "full.diff", fixtureDiff)
	writeUnder(t, filepath.Join(dir, "x-superseded", "legacy"), "review.json", `{"retired":true}`)
	unreadable := filepath.Join(dir, "x-superseded", "legacy", "aux.txt")
	if err := os.WriteFile(unreadable, []byte("retired bytes"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) }) //nolint:errcheck // leaves the temp dir removable
	snapshot, ref := captureSnapshot(dir)
	if ref != nil {
		t.Fatalf("capture = %v, want the output namespace skipped", ref)
	}
	if ref := snapshot.check(dir); ref != nil {
		t.Fatalf("check = %v, want the output namespace skipped", ref)
	}
	if _, bound := snapshot[filepath.Join("x-superseded", "legacy", "review.json")]; bound {
		t.Fatal("inventory bound an artifact under a retired execution")
	}
	if _, bound := snapshot["full.diff"]; !bound {
		t.Fatal("inventory dropped a pinned input")
	}
}

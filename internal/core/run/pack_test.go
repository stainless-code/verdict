package run

import (
	"crypto/sha256"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// packed is a workspace whose first copy was packed, as on Linux and Windows.
func packed(t *testing.T, files map[string]string) (*workspace, string) {
	t.Helper()
	ws, root := fakeCanonical(t, files)
	packNow(t, ws)
	return ws, root
}

func packNow(t *testing.T, ws *workspace) {
	t.Helper()
	if err := ws.packUp(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ws.close(); err != nil {
			t.Error(err)
		}
	})
}

// The first agent gets the first copy itself and the next ones are written from
// the pack. All of them have the same.
func TestEveryAgentGetsTheSameFromAPack(t *testing.T) {
	t.Parallel()
	files := manyFiles()
	ws, root := fakeCanonical(t, files)
	want, _ := viewOf(t, ws, root)
	packNow(t, ws)
	first := ws.tree
	for n := range 3 {
		v, strays := viewOf(t, ws, root)
		requireSameTree(t, v, want)
		shut(t, v)
		wantStrays(t, strays())
		rewriteUnseen(t, filepath.Join(v.cwd, "flat", "f7.txt"), []byte("FILE 7\n"))
		wantStrays(t, strays(), "flat/f7.txt")
		if _, err := os.Lstat(first); !os.IsNotExist(err) {
			t.Errorf("agent %d: the first copy is still there, and nobody uses it: %v", n+1, err)
		}
	}
}

func requireSameTree(t *testing.T, v, want *view) {
	t.Helper()
	if got, want := slices.Sorted(maps.Keys(v.tree)), slices.Sorted(maps.Keys(want.tree)); !slices.Equal(got, want) {
		t.Fatalf("%d files, want %d", len(got), len(want))
	}
	for rel, was := range want.tree {
		got := v.tree[rel]
		if !got.like(&was) {
			t.Errorf("%s is noted with %d bytes, %v, %v; want %d, %v, %v", rel, got.size, got.mode, got.mtime, was.size, was.mode, was.mtime)
		}
		raw, err := os.ReadFile(filepath.Join(v.cwd, filepath.FromSlash(rel)))
		if err != nil || sha256.Sum256(raw) != was.sum {
			t.Errorf("%s holds %q (%v)", rel, raw, err)
		}
	}
}

func TestAgentsAtOnceShareAPack(t *testing.T) {
	t.Parallel()
	files := manyFiles()
	ws, root := packed(t, files)
	for range 4 {
		t.Run("agent", func(t *testing.T) {
			t.Parallel()
			v, strays := viewOf(t, ws, root)
			if len(v.tree) != len(files) {
				t.Errorf("%d files, want %d", len(v.tree), len(files))
			}
			shut(t, v)
			wantStrays(t, strays())
		})
	}
}

func TestAPackLeavesOutWhatAnAgentMayNotSee(t *testing.T) {
	t.Parallel()
	ws, root := packed(t, map[string]string{"a.go": asWritten, "skills/y.md": asWritten})
	for range 2 {
		v, err := ws.open(t.Context(), bundleDir(root), here, 30, "skills")
		if err != nil {
			t.Fatal(err)
		}
		discardLater(t, v)
		if _, err := os.Lstat(filepath.Join(v.cwd, "skills")); !os.IsNotExist(err) || len(v.tree) != 1 {
			t.Errorf("the copy holds %v, and skills: %v", slices.Sorted(maps.Keys(v.tree)), err)
		}
	}
	v, _ := viewOf(t, ws, root)
	if len(v.tree) != 2 {
		t.Errorf("another agent, which may see them, gets %v", slices.Sorted(maps.Keys(v.tree)))
	}
}

func TestAFirstCopyThatChangedIsNotPacked(t *testing.T) {
	t.Parallel()
	for name, change := range withALinkMore() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ws, _ := fakeCanonical(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
			openFolder(t, ws.tree)
			change(t, ws.tree)
			if err := ws.packUp(t.Context()); err == nil || !strings.Contains(err.Error(), "changed after it was taken") {
				t.Errorf("err = %v, want a refusal", err)
			}
		})
	}
}

func openFolder(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

// Between the packing and the first agent the first copy can change too.
func TestAFirstCopyThatChangedIsNotHandedOver(t *testing.T) {
	t.Parallel()
	for name, change := range withALinkMore() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ws, root := packed(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
			openFolder(t, ws.tree)
			change(t, ws.tree)
			refusesNext(t, ws, root)
		})
	}
}

func TestAPackThatChangedGivesNoCopy(t *testing.T) {
	t.Parallel()
	ws, root := packed(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
	viewOf(t, ws, root) // takes the first copy
	if _, err := ws.pack.file.WriteAt([]byte("0"), 0); err != nil {
		t.Fatal(err)
	}
	v, err := ws.open(t.Context(), bundleDir(root), here, 30)
	if err == nil {
		discardLater(t, v)
	}
	if err == nil || !strings.Contains(err.Error(), "changed after it was taken") {
		t.Errorf("err = %v, want a refusal", err)
	}
}

// Nothing of the reviewed code stays on the disk, whoever used it.
func TestClosingLeavesNothingOfAPack(t *testing.T) {
	t.Parallel()
	for name, agents := range map[string]int{"no agent came": 0, "one did": 1, "two did": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireNothingLeft(t, agents)
		})
	}
}

func requireNothingLeft(t *testing.T, agents int) {
	t.Helper()
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten})
	first := ws.tree
	packNow(t, ws)
	p := ws.pack
	for range agents {
		v, err := ws.open(t.Context(), bundleDir(root), here, 30)
		if err != nil {
			t.Fatal(err)
		}
		if err := v.discard(); err != nil {
			t.Error(err)
		}
	}
	if err := errors.Join(ws.close(), p.file.Close()); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the pack was still open: %v", err)
	}
	requireGone(t, first, filepath.Join(ws.base, "*"))
}

// On Windows a folder can be neither renamed nor deleted while a file in it is
// open.
func TestAFirstCopyThatCannotBeMovedIsNoReasonToRefuse(t *testing.T) {
	t.Parallel()
	ws, root := fakeCanonical(t, manyFiles())
	want, _ := viewOf(t, ws, root)
	first, tries := ws.tree, 0
	above := filepath.Dir(first)
	t.Cleanup(func() { openFolder(t, above) })
	ws.rename = func(string, string) error {
		tries++
		return errors.Join(os.Chmod(above, 0o500), errors.New("a file in it is open"))
	}
	packNow(t, ws)
	for range 2 {
		v, strays := viewOf(t, ws, root)
		requireSameTree(t, v, want)
		shut(t, v)
		wantStrays(t, strays())
	}
	if tries != 1 {
		t.Errorf("%d tries to hand it over, want 1: an agent ran beside it by then", tries)
	}
	openFolder(t, above)
	if err := ws.close(); err != nil {
		t.Error(err)
	}
	requireGone(t, first)
}

func requireGone(t *testing.T, patterns ...string) {
	t.Helper()
	for _, pattern := range patterns {
		if left, err := filepath.Glob(pattern); err != nil || len(left) != 0 {
			t.Errorf("left behind: %q, %v", left, err)
		}
	}
}

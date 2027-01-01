package run

import (
	"bytes"
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
)

func sumsOf(t *testing.T, dir string) contenttree.Sums {
	t.Helper()
	sums := contenttree.Sums{}
	if err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		if d.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(p)
		sums[rel] = sha256.Sum256(raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return sums
}

// openedView is the copy of an agent before it is made read-only, and what
// names the agent's changes in the end.
func openedView(t *testing.T, files map[string]string) (*view, func() []string) {
	t.Helper()
	ws, root := fakeCanonical(t, files)
	return viewOf(t, ws, root)
}

func viewOf(t *testing.T, ws *workspace, root string) (*view, func() []string) {
	t.Helper()
	expect := expectedArtifacts(here, reviewFile, nil)
	v, err := ws.open(t.Context(), bundleDir(root), here, 30)
	if err != nil {
		t.Fatal(err)
	}
	discardLater(t, v)
	return v, func() []string { return v.settle(bundleDir(root), expect).strays }
}

func discardLater(t *testing.T, v *view) {
	t.Helper()
	t.Cleanup(func() {
		if err := v.discard(); err != nil {
			t.Error(err)
		}
	})
}

func shut(t *testing.T, v *view) {
	t.Helper()
	if err := v.shutUnless(false); err != nil {
		t.Fatal(err)
	}
}

// rewriteUnseen changes a file and puts its mode, size and time back.
func rewriteUnseen(t *testing.T, name string, body []byte) {
	t.Helper()
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(body)) != info.Size() {
		t.Fatalf("%d bytes for the %d of %s", len(body), info.Size(), name)
	}
	for _, step := range []func() error{
		func() error { return os.Chmod(name, 0o600) },
		func() error { return os.WriteFile(name, body, 0o600) },
		func() error { return os.Chtimes(name, info.ModTime(), info.ModTime()) },
		func() error { return os.Chmod(name, info.Mode()) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	asWritten = "original"
	replaced  = "0riginal"
)

func wantStrays(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("discarded writes = %q, want %q", got, want)
	}
}

func TestARewriteIsNamedWhateverTheSizeOfTheFile(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("a", 3*mebibyte)
	v, strays := openedView(t, map[string]string{
		"big.go": big, "deep/er/small.go": asWritten, "same.go": asWritten, "untouched.go": asWritten, "empty.go": "",
	})
	shut(t, v)
	rewriteUnseen(t, filepath.Join(v.cwd, "big.go"), []byte(big[1:]+"b"))
	rewriteUnseen(t, filepath.Join(v.cwd, "deep", "er", "small.go"), []byte(replaced))
	rewriteUnseen(t, filepath.Join(v.cwd, "same.go"), []byte(asWritten))
	wantStrays(t, strays(), "big.go", "deep/er/small.go")
}

// A process that an earlier agent left behind can reach a copy before it is
// made read-only.
func TestAChangeBeforeTheCopyIsShutIsNamed(t *testing.T) {
	t.Parallel()
	v, strays := openedView(t, map[string]string{"a.go": asWritten, "b.go": asWritten, "c.go": asWritten})
	diff := filepath.Join(v.bundle, "full.diff")
	raw, err := os.ReadFile(diff)
	if err != nil {
		t.Fatal(err)
	}
	rewriteUnseen(t, diff, bytes.Replace(raw, []byte("new"), []byte("old"), 1))
	rewriteUnseen(t, filepath.Join(v.cwd, "a.go"), []byte(replaced))
	if err := os.Remove(filepath.Join(v.cwd, "b.go")); err != nil {
		t.Fatal(err)
	}
	writeUnder(t, v.cwd, "new.go", asWritten)
	shut(t, v)
	wantStrays(t, strays(), ".verdict/state/42/full.diff", "a.go", "b.go", "new.go")
}

// The hook runs before each file is copied, so the one before it is in the copy
// already.
func TestAChangeWhileTheRestIsCopiedIsNamed(t *testing.T) {
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten, "z.go": asWritten})
	restore := identityTaken
	t.Cleanup(func() { identityTaken = restore })
	last, reached := filepath.Join(ws.tree, "z.go"), 0
	identityTaken = func(at string) {
		if at != last {
			return
		}
		copies, err := filepath.Glob(filepath.Join(ws.base, "*", ws.name, "a.go"))
		if err != nil {
			t.Error(err)
		}
		for _, name := range copies {
			reached++
			rewriteUnseen(t, name, []byte(replaced))
		}
	}
	v, strays := viewOf(t, ws, root)
	shut(t, v)
	if reached != 1 {
		t.Fatalf("%d copies were reached, want one", reached)
	}
	wantStrays(t, strays(), "a.go")
}

func TestAModeSetBeforeTheCopyIsShutIsTakenBack(t *testing.T) {
	t.Parallel()
	v, strays := openedView(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
	for name, mode := range map[string]os.FileMode{"a.go": 0o777, "b.go": 0} {
		if err := os.Chmod(filepath.Join(v.cwd, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	shut(t, v)
	wantStrays(t, strays())
	for _, name := range []string{"a.go", "b.go"} {
		if info, err := os.Lstat(filepath.Join(v.cwd, name)); err != nil || info.Mode().Perm()&0o333 != 0 {
			t.Errorf("%s: %v, %v", name, info.Mode(), err)
		}
	}
}

// whileCopied runs do once the copy has come to at, so that it has listed the
// folder of at and not yet read what follows it there.
func whileCopied(t *testing.T, at string, do func()) {
	t.Helper()
	restore := identityTaken
	var reached atomic.Bool
	t.Cleanup(func() {
		identityTaken = restore
		if !reached.Load() {
			t.Errorf("the copy never came to %s", at)
		}
	})
	identityTaken = func(path string) {
		if path == at && reached.CompareAndSwap(false, true) {
			do()
		}
	}
}

// Two agents at once share the bundle, and verdict replaces files in it for one
// while it copies it for the other.
func TestAFileOnItsWayToAnothersPlaceIsNoneOfTheBundle(t *testing.T) {
	t.Run("gone before it is read", func(t *testing.T) {
		requireLeftOut(t, func(staged string) {
			if err := os.Remove(staged); err != nil {
				t.Error(err)
			}
		})
	})
	t.Run("still there", func(t *testing.T) { requireLeftOut(t, func(string) {}) })
}

func requireLeftOut(t *testing.T, meanwhile func(staged string)) {
	t.Helper()
	const staged = ".tmp-659752316"
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten})
	dir := bundleDir(root)
	writeUnder(t, dir, ".first", "x")
	writeUnder(t, dir, staged, "x")
	whileCopied(t, filepath.Join(dir, ".first"), func() { meanwhile(filepath.Join(dir, staged)) })
	v, strays := viewOf(t, ws, root)
	shut(t, v)
	if _, err := os.Lstat(filepath.Join(v.bundle, staged)); !os.IsNotExist(err) {
		t.Errorf("the copy has the file: %v", err)
	}
	wantStrays(t, strays())
}

// Any other file of the bundle is one that the agent is to read.
func TestABundleThatLosesAFileMeanwhileGivesNoCopy(t *testing.T) {
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten})
	first := filepath.Join(bundleDir(root), ".first")
	writeUnder(t, filepath.Dir(first), filepath.Base(first), "x")
	whileCopied(t, first, func() {
		if err := os.Remove(filepath.Join(bundleDir(root), "full.diff")); err != nil {
			t.Error(err)
		}
	})
	if v, err := ws.open(t.Context(), bundleDir(root), here, 30); err == nil {
		discardLater(t, v)
		t.Error("a copy without the diff was given")
	}
}

func TestAFileInThePlaceOfAnotherIsNamed(t *testing.T) {
	t.Parallel()
	v, strays := openedView(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
	name, other := filepath.Join(v.cwd, "a.go"), filepath.Join(v.tmp, "other")
	info, err := os.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte(replaced), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, name); err != nil {
		t.Fatal(err)
	}
	shut(t, v)
	wantStrays(t, strays(), "a.go")
}

// A second name of a file is a way to write it that its folder does not show.
func TestASecondNameOfAFileIsNamed(t *testing.T) {
	t.Parallel()
	v, strays := openedView(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
	if err := os.Link(filepath.Join(v.cwd, "a.go"), filepath.Join(v.tmp, "second")); err != nil {
		t.Skipf("no hard link here: %v", err)
	}
	shut(t, v)
	wantStrays(t, strays(), "a.go")
}

func TestFilesThatCannotBeReachedAreNamed(t *testing.T) {
	t.Parallel()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	files := []walked{{rel: "gone/a.go"}, {rel: "gone/b.go"}}
	for _, at := range []*os.Root{root, nil} {
		wantStrays(t, (&view{}).changedFiles(at, "gone", files), "gone/a.go", "gone/b.go")
	}
}

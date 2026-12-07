package readcommon

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// linkTree is a root with a file, an unreadable file and, outside it, a third.
// Its methods change what is in it, and fail its test if they cannot.
type linkTree struct {
	t            *testing.T
	root         *os.Root
	dir, outside string
}

func newLinkTree(t *testing.T) *linkTree {
	t.Helper()
	tree := &linkTree{t: t, dir: t.TempDir(), outside: filepath.Join(t.TempDir(), "outside")}
	mustWrite(t, filepath.Join(tree.dir, "leaf"), 0o600)
	mustWrite(t, filepath.Join(tree.dir, "target"), 0o600)
	mustWrite(t, filepath.Join(tree.dir, "closed"), 0o000)
	mustWrite(t, tree.outside, 0o600)
	root, err := os.OpenRoot(tree.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	tree.root = root
	return tree
}

func mustWrite(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte("body"), mode); err != nil {
		t.Fatal(err)
	}
}

// link makes a link at name below the tree that points to target.
func (tree *linkTree) link(target, name string) {
	tree.t.Helper()
	if err := os.Symlink(target, filepath.Join(tree.dir, name)); err != nil {
		tree.t.Skipf("symlink creation unavailable: %v", err)
	}
}

// replace puts a link to target where the leaf is.
func (tree *linkTree) replace(target string) {
	tree.t.Helper()
	tree.remove()
	tree.link(target, "leaf")
}

func (tree *linkTree) remove() {
	tree.t.Helper()
	if err := os.Remove(filepath.Join(tree.dir, "leaf")); err != nil {
		tree.t.Fatal(err)
	}
}

func (tree *linkTree) rename(from, to string) {
	tree.t.Helper()
	if err := os.Rename(filepath.Join(tree.dir, from), filepath.Join(tree.dir, to)); err != nil {
		tree.t.Fatal(err)
	}
}

func (tree *linkTree) linkToItself() {
	tree.rename("leaf", "moved")
	tree.link("moved", "leaf")
}

func (tree *linkTree) linkAside() {
	tree.rename("leaf", "moved")
	tree.link("gone", "leaf")
}

func (tree *linkTree) restoreLeaf() { tree.rename("moved", "leaf") }

// needsClosedFiles skips where a file's mode cannot keep this user out of it.
func needsClosedFiles(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a mode does not stop this user reading a file")
	}
}

// refusedAsLink fails unless err is the link refusal and nothing was opened.
func refusedAsLink(t *testing.T, f *os.File, err error) {
	t.Helper()
	if err == nil {
		raw, rerr := io.ReadAll(f)
		_ = f.Close()
		t.Fatalf("opened and read %q (%v), want it refused", raw, rerr)
	}
	if !errors.Is(err, ErrSymlinkPath) || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want %v", err, ErrSymlinkPath)
	}
}

// aroundOpen runs before and after the open between the two looks at the name.
// The test that calls it must not be parallel.
func aroundOpen(t *testing.T, before, after func()) {
	t.Helper()
	restore := openLeaf
	t.Cleanup(func() { openLeaf = restore })
	openLeaf = func(root *os.Root, name string) (*os.File, error) {
		before()
		f, err := restore(root, name)
		after()
		return f, err
	}
}

// links are the final links [os.Root] would follow and report as whatever is
// at their other end.
var links = map[string]struct {
	target func(*linkTree) string
	closed bool
}{
	"to a file":             {target: func(*linkTree) string { return "target" }},
	"to nothing":            {target: func(*linkTree) string { return "gone" }},
	"out of the root":       {target: func(tree *linkTree) string { return tree.outside }},
	"to an unreadable file": {target: func(*linkTree) string { return "closed" }, closed: true},
}

// TestOpenNoFollowInNeverOpensALink proves each of them is refused before any
// open. It is not parallel: it watches the seam every such open passes through.
func TestOpenNoFollowInNeverOpensALink(t *testing.T) {
	for name, c := range links {
		t.Run(name, func(t *testing.T) {
			if c.closed {
				needsClosedFiles(t)
			}
			tree := newLinkTree(t)
			tree.replace(c.target(tree))
			refusedUnopened(tree)
		})
	}
}

// refusedUnopened fails unless the leaf is refused with no open of it.
func refusedUnopened(tree *linkTree) {
	tree.t.Helper()
	opened := false
	aroundOpen(tree.t, func() { opened = true }, func() {})
	f, err := OpenNoFollowIn(tree.root, "leaf")
	refusedAsLink(tree.t, f, err)
	if opened {
		tree.t.Error("the link was opened")
	}
}

// swaps are what can happen to the leaf between the two looks at it.
var swaps = map[string]struct {
	before, after func(*linkTree)
	closed        bool
}{
	"a link to nothing":          {before: func(tree *linkTree) { tree.replace("gone") }},
	"a link out of the root":     {before: func(tree *linkTree) { tree.replace(tree.outside) }},
	"a link to an unreadable":    {before: func(tree *linkTree) { tree.replace("closed") }, closed: true},
	"a link to the file seen":    {before: (*linkTree).linkToItself},
	"nothing":                    {before: (*linkTree).remove},
	"another unreadable file":    {before: func(tree *linkTree) { tree.rename("closed", "leaf") }, closed: true},
	"a link to nothing and back": {before: (*linkTree).linkAside, after: (*linkTree).restoreLeaf},
	"the removal of the opened":  {after: (*linkTree).remove},
}

// step is change made to the tree, or nothing when there is none.
func (tree *linkTree) step(change func(*linkTree)) func() {
	return func() {
		if change != nil {
			change(tree)
		}
	}
}

// TestOpenNoFollowInRefusesASwapDuringTheOpen proves no change to the leaf
// under the open reads as a missing file or as what a link names. It is not
// parallel: it replaces the seam every such open passes through.
func TestOpenNoFollowInRefusesASwapDuringTheOpen(t *testing.T) {
	for name, c := range swaps {
		t.Run(name, func(t *testing.T) {
			if c.closed {
				needsClosedFiles(t)
			}
			tree := newLinkTree(t)
			aroundOpen(t, tree.step(c.before), tree.step(c.after))
			f, err := OpenNoFollowIn(tree.root, "leaf")
			refusedAsLink(t, f, err)
		})
	}
}

// TestALinkToNothingIsNotAMissingFile proves only a name with nothing at it
// reads as missing, through either open.
func TestALinkToNothingIsNotAMissingFile(t *testing.T) {
	t.Parallel()
	tree := newLinkTree(t)
	tree.link("gone", "dangling")
	if err := os.Mkdir(filepath.Join(tree.dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	tree.link("sub", "linked")
	for name, open := range map[string]func(*os.Root, string) (*os.File, error){
		"OpenNoFollowIn": OpenNoFollowIn, "OpenNoBlockIn": OpenNoBlockIn,
	} {
		for _, at := range []string{"dangling", "dangling/x"} {
			missingIs(t, tree, name, open, at, ErrSymlinkPath)
		}
		for _, at := range []string{"gone", "gone/x", "linked/x"} {
			missingIs(t, tree, name, open, at, fs.ErrNotExist)
		}
	}
}

// missingIs fails unless opening at fails as want alone.
func missingIs(t *testing.T, tree *linkTree, name string, open func(*os.Root, string) (*os.File, error), at string,
	want error,
) {
	t.Helper()
	f, err := open(tree.root, at)
	if err == nil {
		_ = f.Close()
		t.Errorf("%s(%s) opened", name, at)
		return
	}
	if !errors.Is(err, want) || errors.Is(err, fs.ErrNotExist) && errors.Is(err, ErrSymlinkPath) {
		t.Errorf("%s(%s) = %v, want %v", name, at, err, want)
	}
}

package contenttree_test

import (
	"os"
	"path/filepath"
	"testing"
)

// core.attributesFile may be relative: git looks from the top of its working
// tree then, and a copy is another one.
func TestACopyKnowsTheCheckoutsOwnAttributesFile(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ file, attributes string }{
		"at the top":         {"own-attributes", "*.txt text\n"},
		"with a line ending": {"own-attributes", "*.txt text eol=crlf\n"},
		"in a folder":        {"build/own-attributes", "*.txt text\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireKnown(t, tc.file, tc.attributes)
		})
	}
}

func requireKnown(t *testing.T, file, attributes string) {
	t.Helper()
	root, g := repo(t)
	write(t, root, "a.txt", "one\n")
	git(t, root, "add", "a.txt")
	git(t, root, "commit", "-q", "-m", "a")
	git(t, root, "config", "core.attributesFile", file)
	write(t, root, file, attributes)
	write(t, root, "a.txt", "one\r\ntwo\r\n")
	want := mustTree(t, g)
	snap := snapshot(t, g)
	if snap.content.Tree != want {
		t.Errorf("the snapshot names %s, the checkout %s", snap.content.Tree, want)
	}
	dest := copyDest(t)
	if _, err := g.Copy(t.Context(), dest, all); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{snap.dir, dest} {
		requireBytes(t, filepath.Join(dir, "a.txt"), "one\ntwo\n")
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(file))); !os.IsNotExist(err) {
			t.Errorf("%s has the attributes file, which nobody tracks: %v", dir, err)
		}
	}
}

// An expanded $Id$ stays in the snapshot, and git has to clean it there again.
func TestASnapshotKnowsTheCheckoutsOwnAttributesFileForIdent(t *testing.T) {
	t.Parallel()
	root, g := repo(t)
	git(t, root, "config", "core.attributesFile", "own-attributes")
	write(t, root, "own-attributes", "id.txt ident\n")
	write(t, root, "id.txt", "hello $Id$ world\n")
	git(t, root, "add", "id.txt")
	git(t, root, "commit", "-q", "-m", "ident")
	head := git(t, root, "rev-parse", "HEAD^{tree}")
	checkoutAfresh(t, root, "id.txt")
	if snap := snapshot(t, g); snap.content.Tree != head {
		t.Errorf("the snapshot names %s, want the commit's tree %s", snap.content.Tree, head)
	}
}

// A name that leaves the tree means a file beside the checkout. Beside the copy
// is a folder for everybody's temporary files.
func TestACopyTakesNoAttributesFileFromBesideItself(t *testing.T) {
	t.Parallel()
	root, g := repo(t)
	git(t, root, "config", "core.attributesFile", "../own-attributes")
	write(t, filepath.Dir(root), "own-attributes", "*.txt text\n")
	write(t, root, "a.txt", "one\n")
	git(t, root, "add", "a.txt")
	git(t, root, "commit", "-q", "-m", "a")
	write(t, root, "a.txt", "one\r\ntwo\r\n")
	beside := t.TempDir()
	write(t, beside, "own-attributes", "*.txt -text\n")
	dest := filepath.Join(beside, "snap")
	got, err := g.Snapshot(t.Context(), dest)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeCheckout(t, g, dest) })
	if want := mustTree(t, g); got.Tree != want {
		t.Errorf("the snapshot names %s, the checkout %s", got.Tree, want)
	}
}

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

	"github.com/stainless-code/verdict/internal/contenttree"
)

// refusesNext takes the look at the times for one that saw nothing.
func refusesNext(t *testing.T, ws *workspace, root string) {
	t.Helper()
	before, err := filepath.Glob(filepath.Join(ws.base, contenttree.SnapshotPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	if ws.print, err = fingerprint(ws.tree); err != nil {
		t.Fatal(err)
	}
	v, err := ws.open(t.Context(), bundleDir(root), here, 30)
	if err == nil {
		discardLater(t, v)
	}
	if err == nil || !strings.Contains(err.Error(), "changed after it was taken") {
		t.Errorf("a changed first copy gave another (err = %v)", err)
	}
	if left, err := filepath.Glob(filepath.Join(ws.base, contenttree.SnapshotPrefix+"*")); err != nil || len(left) != len(before) {
		t.Errorf("left behind: %q, %v", left, err)
	}
}

var changesOfTheFirst = map[string]func(t *testing.T, dir string){
	"a rewrite": func(t *testing.T, dir string) {
		t.Helper()
		rewriteUnseen(t, filepath.Join(dir, "a.go"), []byte(replaced))
	},
	"a file more": func(t *testing.T, dir string) {
		t.Helper()
		writeUnder(t, dir, "new.go", asWritten)
	},
	"a file less": func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, "a.go")); err != nil {
			t.Fatal(err)
		}
	},
	"a link in its place": func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Symlink("b.go", filepath.Join(dir, "link")); err != nil {
			t.Skipf("no symlink here: %v", err)
		}
		replaceFile(t, filepath.Join(dir, "link"), filepath.Join(dir, "a.go"))
	},
}

// replaceFile renames from to to, which may be read-only: Windows does not
// rename over such a file.
func replaceFile(t *testing.T, from, to string) {
	t.Helper()
	if err := errors.Join(os.Remove(to), os.Rename(from, to)); err != nil {
		t.Fatal(err)
	}
}

func TestAChangedFirstCopyGivesNoOther(t *testing.T) {
	t.Parallel()
	for name, change := range changesOfTheFirst {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
			if err := errors.Join(os.Chmod(ws.tree, 0o700), os.Chmod(filepath.Join(ws.tree, "a.go"), 0o600)); err != nil {
				t.Fatal(err)
			}
			change(t, ws.tree)
			refusesNext(t, ws, root)
		})
	}
}

func TestWhatACopyLeavesOutIsNoChange(t *testing.T) {
	t.Parallel()
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten, "skills/one/x.md": asWritten, "skills.md": asWritten})
	v, err := ws.open(t.Context(), bundleDir(root), here, 30, "skills")
	if err != nil {
		t.Fatal(err)
	}
	discardLater(t, v)
	if got := slices.Sorted(maps.Keys(v.tree)); !slices.Equal(got, []string{"a.go", "skills.md"}) {
		t.Errorf("the copy holds %q", got)
	}
}

func TestSpelled(t *testing.T) {
	t.Parallel()
	one, two := sha256.Sum256([]byte("one")), sha256.Sum256([]byte("two"))
	dir := t.TempDir()
	writeUnder(t, dir, filepath.Join("Dir", "a.go"), "one")
	writeUnder(t, dir, filepath.Join("Dir", "b.go"), "two")
	if err := spelled(contenttree.Sums{"Dir/a.go": one, "Dir/b.go": two}, dir); err != nil {
		t.Errorf("the same names: %v", err)
	}
	for name, sums := range map[string]contenttree.Sums{
		"a file nobody wrote": {"Dir/a.go": one},
		"a file that is gone": {"Dir/a.go": one, "Dir/b.go": two, "Dir/c.go": two},
	} {
		if err := spelled(sums, dir); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "dir")); err != nil {
		t.Skip("this disk keeps case apart")
	}
	folded := contenttree.Sums{"Dir/a.go": one, "dir/B.go": two}
	if err := spelled(folded, dir); err != nil || !maps.Equal(folded, contenttree.Sums{"Dir/a.go": one, "Dir/b.go": two}) {
		t.Errorf("spelled as in the index: %v, %v", err, slices.Sorted(maps.Keys(folded)))
	}
}

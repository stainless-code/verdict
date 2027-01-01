package contenttree_test

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
)

const outside = "not from a tracked file"

func all(contenttree.File) bool { return true }

func copyDest(t *testing.T) string {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "copy")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := contenttree.RemoveTree(dest); err != nil {
			t.Error(err)
		}
	})
	return dest
}

func filesIn(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p) //nolint:errcheck // p lies below dir
		out[filepath.ToSlash(rel)] = string(raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func requireOnlyTracked(t *testing.T, dest string) {
	t.Helper()
	for name, body := range filesIn(t, dest) {
		if strings.Contains(body, outside) {
			t.Errorf("%s holds a file that is not tracked", name)
		}
	}
}

// swapForLink puts a link to a folder outside in the place of dir, with a file
// of each name in it.
func swapForLink(t *testing.T, root, dir string, names ...string) {
	t.Helper()
	target := t.TempDir()
	for _, name := range names {
		write(t, target, name, outside+"\n")
	}
	at := filepath.Join(root, filepath.FromSlash(dir))
	if err := os.Rename(at, at+".was"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("no symlink here: %v", err)
	}
}

func fileForLink(t *testing.T, at, target string) {
	t.Helper()
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("no symlink here: %v", err)
	}
}

func deepRepo(t *testing.T) (string, contenttree.Git) {
	t.Helper()
	root, g := repo(t)
	write(t, root, "a/first.txt", "first\n")
	write(t, root, "conf/deep/key.txt", "tracked\n")
	write(t, root, "conf/plain.txt", "plain\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "deep")
	return root, g
}

func TestCopyRefusesAFolderSwappedForALink(t *testing.T) {
	t.Parallel()
	for dir, name := range map[string]string{"conf": "deep/key.txt", "conf/deep": "key.txt"} {
		t.Run(dir, func(t *testing.T) {
			t.Parallel()
			root, g := deepRepo(t)
			swapForLink(t, root, dir, name)
			dest := copyDest(t)
			_, err := g.Copy(t.Context(), dest, all)
			if err == nil || !strings.Contains(err.Error(), "conf/deep/key.txt") {
				t.Errorf("err = %v, want a refusal that names the file", err)
			}
			requireOnlyTracked(t, dest)
		})
	}
}

// A folder that a link to an empty one replaced holds none of its files any
// more: that is a deletion, as git sees it.
func TestCopyTakesFilesALinkNoLongerLeadsToAsDeleted(t *testing.T) {
	t.Parallel()
	root, g := deepRepo(t)
	swapForLink(t, root, "conf", "other.txt")
	dest := copyDest(t)
	if _, err := g.Copy(t.Context(), dest, all); err != nil {
		t.Fatal(err)
	}
	if got := filesIn(t, dest); len(got) != 3 || got["a/first.txt"] == "" {
		t.Errorf("the copy holds %v", got)
	}
}

func TestCopyRefusesALinkThatAppearsWhileItRuns(t *testing.T) {
	t.Parallel()
	for name, swap := range map[string]func(t *testing.T, root string){
		"folder": func(t *testing.T, root string) { t.Helper(); swapForLink(t, root, "conf", "deep/key.txt", "plain.txt") },
		"file": func(t *testing.T, root string) {
			t.Helper()
			target := t.TempDir()
			write(t, target, "secret", outside+"\n")
			fileForLink(t, filepath.Join(root, "conf", "plain.txt"), filepath.Join(target, "secret"))
		},
		// [os.Root] follows a link to a neighbor.
		"file beside it": func(t *testing.T, root string) {
			t.Helper()
			write(t, root, "conf/.env", outside+"\n")
			fileForLink(t, filepath.Join(root, "conf", "plain.txt"), ".env")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, g := deepRepo(t)
			dest := copyDest(t)
			if _, err := g.Copy(t.Context(), dest, onceLooked(func() { swap(t, root) })); err == nil {
				t.Error("the copy went on")
			}
			requireOnlyTracked(t, dest)
		})
	}
}

// onceLooked takes all, and runs change after the copy has looked at every
// path and before it opens one.
func onceLooked(change func()) func(contenttree.File) bool {
	change = sync.OnceFunc(change)
	return func(contenttree.File) bool {
		change()
		return true
	}
}

func TestCopyTakesAFileAsItIsWhenItIsReached(t *testing.T) {
	t.Parallel()
	root, g := deepRepo(t)
	dest, second := copyDest(t), strings.Repeat("second\n", 1000)
	if _, err := g.Copy(t.Context(), dest, onceLooked(func() {
		write(t, root, "a/first.txt", second)
		if err := os.Remove(filepath.Join(root, "conf", "plain.txt")); err != nil {
			t.Error(err)
		}
	})); err != nil {
		t.Fatal(err)
	}
	got := filesIn(t, dest)
	if _, there := got["conf/plain.txt"]; there || got["a/first.txt"] != second {
		t.Errorf("the copy holds %q", slices.Sorted(maps.Keys(got)))
	}
}

// Nothing that is left out may be opened, which it cannot be here.
func TestCopyNeverReadsWhatItLeavesOut(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("every file is readable here")
	}
	root, g := deepRepo(t)
	key := filepath.Join(root, "conf", "deep", "key.txt")
	if err := os.Chmod(key, 0); err != nil {
		t.Fatal(err)
	}
	dest := copyDest(t)
	if _, err := g.Copy(t.Context(), dest, func(f contenttree.File) bool { return f.Path != "conf/deep/key.txt" }); err != nil {
		t.Fatalf("the copy opened a file that it leaves out: %v", err)
	}
	if got := filesIn(t, dest); got["conf/deep/key.txt"] != "" || got["conf/plain.txt"] != "plain\n" {
		t.Errorf("the copy holds %v", got)
	}
}

func TestCopyIsReadOnly(t *testing.T) {
	t.Parallel()
	_, g := deepRepo(t)
	dest := copyDest(t)
	if _, err := g.Copy(t.Context(), dest, all); err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(dest, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil && info.Mode()&0o222 != 0 && (runtime.GOOS != "windows" || !d.IsDir()) {
			t.Errorf("%s has mode %v", p, info.Mode())
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCopyHoldsNoBigFileInMemory(t *testing.T) {
	const size = 256 << 20
	root, g := repo(t)
	big, err := os.Create(filepath.Join(root, "big.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := big.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err := big.Close(); err != nil {
		t.Fatal(err)
	}
	git(t, root, "add", "-N", "big.bin")
	dest := copyDest(t)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := g.Copy(t.Context(), dest, all); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > size/4 {
		t.Errorf("the copy of a file of %d MiB allocated %d MiB", size>>20, used>>20)
	}
	if info, err := os.Stat(filepath.Join(dest, "big.bin")); err != nil || info.Size() != size {
		t.Errorf("the copy of the big file: %v, %v", info, err)
	}
}

func TestCopyLeavesTheRepositoryAlone(t *testing.T) {
	t.Parallel()
	root, g := deepRepo(t)
	write(t, root, "a/first.txt", "edited\n")
	index, objects := readIndex(t, root), git(t, root, "count-objects")
	if _, err := g.Copy(t.Context(), copyDest(t), all); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(index, readIndex(t, root)) {
		t.Error("the copy rewrote the user's index")
	}
	if now := git(t, root, "count-objects"); now != objects {
		t.Errorf("the copy left objects behind: %s, before %s", now, objects)
	}
}

// spelled puts files into the index and on disk under names that git add would
// bring to one spelling where the disk has one folder for both.
func spelled(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, name := range names {
		write(t, root, name, name+"\n")
		id := git(t, root, "hash-object", "-w", "--no-filters", "--", name)
		git(t, root, "update-index", "--add", "--cacheinfo", "100644,"+id+","+name)
	}
}

// On a disk that ignores case or normal form both names are one folder.
func TestCopyTakesAFolderThatTheIndexSpellsInTwoWays(t *testing.T) {
	t.Parallel()
	t.Run("case", func(t *testing.T) { copySpelled(t, "Dir/sub/one", "dir/sub/two", "DIR/three") })
	t.Run("normal form", func(t *testing.T) { copySpelled(t, "caf\u00e9/sub/one", "cafe\u0301/sub/two") })
}

func copySpelled(t *testing.T, names ...string) {
	t.Helper()
	root, g := repo(t)
	git(t, root, "config", "core.precomposeunicode", "false")
	spelled(t, root, names...)
	dest := copyDest(t)
	if _, err := g.Copy(t.Context(), dest, all); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if raw, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(name))); err != nil || string(raw) != name+"\n" {
			t.Errorf("%+q holds %q, %v", name, raw, err)
		}
	}
}

// Where two names of the index are one file, no copy can hold both, whatever
// git makes of their content.
func TestCopyRefusesAFileThatTheIndexSpellsInTwoWays(t *testing.T) {
	t.Parallel()
	for what, attributes := range map[string]string{"as it is": "* -text\n", "line endings": "* text\n", "ident": "* ident\n"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			root, g := repo(t)
			write(t, root, ".gitattributes", attributes)
			spelled(t, root, "same.txt", "Same.txt")
			write(t, root, "same.txt", "one\r\n")
			_, lerr := os.Lstat(filepath.Join(root, "SAME.TXT"))
			_, err := g.Copy(t.Context(), copyDest(t), all)
			if folds := lerr == nil; folds != (err != nil) {
				t.Errorf("one file for both = %t, err = %v", folds, err)
			}
		})
	}
}

func TestRemoveTreeRemovesWhatACommandShut(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "shut")
	write(t, dir, "a/b/file", "x\n")
	write(t, dir, "a/unreadable/file", "x\n")
	kept := filepath.Join(t.TempDir(), "kept")
	write(t, filepath.Dir(kept), "kept", "x\n")
	shut(t, filepath.Dir(kept), "kept", 0o444) // RemoveTree would give it 0600
	t.Cleanup(func() { shut(t, filepath.Dir(kept), "kept", 0o600) })
	before, err := os.Stat(kept)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kept, filepath.Join(dir, "a", "link")); err != nil {
		t.Logf("no symlink here: %v", err)
	}
	shut(t, dir, "a/b/file", 0o400)
	shut(t, dir, "a/unreadable/file", 0)
	shut(t, dir, "a/unreadable", 0)
	shut(t, dir, "a/b", 0o500)
	shut(t, dir, "a", 0o500)
	shut(t, dir, ".", 0o500)
	if err := contenttree.RemoveTree(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the tree is still there: %v", err)
	}
	if info, err := os.Stat(kept); err != nil || info.Mode() != before.Mode() {
		t.Errorf("what a link led to was changed: %v, %v", info, err)
	}
}

func shut(t *testing.T, dir, name string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(filepath.Join(dir, filepath.FromSlash(name)), mode); err != nil {
		t.Fatal(err)
	}
}

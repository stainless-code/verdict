package run

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// standIn makes what a clone of a folder is: the same names, bytes, modes and
// times. Real ones are made on macOS alone.
func standIn(from, to string) error {
	dirs := map[string]fs.FileMode{}
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		at := to + strings.TrimPrefix(p, from)
		if err != nil || !d.IsDir() {
			return errors.Join(err, sameEntry(p, at, info))
		}
		dirs[at] = info.Mode().Perm()
		return os.Mkdir(at, 0o700)
	})
	for at, mode := range dirs {
		err = errors.Join(err, os.Chmod(at, mode))
	}
	return err
}

func sameEntry(from, to string, info fs.FileInfo) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(from)
		return errors.Join(err, os.Symlink(target, to))
	}
	raw, err := os.ReadFile(from)
	return errors.Join(err, os.WriteFile(to, raw, 0o600), os.Chtimes(to, info.ModTime(), info.ModTime()), os.Chmod(to, info.Mode().Perm()))
}

func cloning(t *testing.T, files map[string]string) (*workspace, string) {
	t.Helper()
	ws, root := fakeCanonical(t, files)
	ws.clone = standIn
	return ws, root
}

func TestAClonedCopyIsTheSameAsOneMadeFileByFile(t *testing.T) {
	t.Parallel()
	files := manyFiles()
	ws, root := cloning(t, files)
	v, strays := viewOf(t, ws, root)
	for rel, body := range files {
		requireCopied(t, ws, v, rel, body)
	}
	cloned := v.tree
	ws.clone = nil
	plain, _ := viewOf(t, ws, root)
	if !maps.Equal(cloned, plain.tree) {
		t.Errorf("the clone is noted as %d files and the plain copy as %d or others", len(cloned), len(plain.tree))
	}
	shut(t, v)
	wantStrays(t, strays())
	rewriteUnseen(t, filepath.Join(v.cwd, "flat", "f7.txt"), []byte("FILE 7\n"))
	wantStrays(t, strays(), "flat/f7.txt")
}

// A clone has everything, so what this agent may not see is taken out of it.
func TestAClonedCopyLeavesOutWhatAnAgentMayNotSee(t *testing.T) {
	t.Parallel()
	ws, root := cloning(t, map[string]string{"a.go": asWritten, "sub/skills/one/x.md": asWritten, "skills/y.md": asWritten, "skills.md": asWritten})
	v, err := ws.open(t.Context(), bundleDir(root), here, 30, "skills")
	if err != nil {
		t.Fatal(err)
	}
	discardLater(t, v)
	for _, gone := range []string{"skills", "sub/skills"} {
		if _, err := os.Lstat(filepath.Join(v.cwd, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", gone, err)
		}
	}
	if got := slices.Sorted(maps.Keys(v.tree)); !slices.Equal(got, []string{"a.go", "skills.md"}) {
		t.Errorf("the copy holds %q", got)
	}
}

// withALinkMore adds what is no file to the changes. A copy made file by file
// leaves a link out and says so.
func withALinkMore() map[string]func(*testing.T, string) {
	changes := maps.Clone(changesOfTheFirst)
	changes["a link more"] = func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Symlink("b.go", filepath.Join(dir, "link")); err != nil {
			t.Skipf("no symlink here: %v", err)
		}
	}
	return changes
}

// Nothing was read while it was cloned, so all of it is read before the agent
// starts.
func TestACloneThatIsNotWhatVerdictWroteIsRefused(t *testing.T) {
	t.Parallel()
	for name, change := range withALinkMore() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ws, root := cloning(t, map[string]string{"a.go": asWritten, "b.go": asWritten})
			ws.clone = func(from, to string) error {
				err := errors.Join(standIn(from, to), os.Chmod(to, 0o700), os.Chmod(filepath.Join(to, "a.go"), 0o600))
				change(t, to)
				return err
			}
			refusesNext(t, ws, root)
		})
	}
}

// Another disk, or one that cannot clone, is no reason to refuse: the copy is
// made file by file, whatever the attempt left.
func TestWithoutACloneTheFilesAreCopied(t *testing.T) {
	t.Parallel()
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten, "sub/b.go": asWritten})
	ws.clone = func(_, to string) error {
		if err := errors.Join(os.Mkdir(to, 0o700), os.WriteFile(filepath.Join(to, "half.go"), nil, 0o400), os.Chmod(to, 0o500)); err != nil {
			t.Error(err)
		}
		return errors.New("cross-device link")
	}
	v, strays := viewOf(t, ws, root)
	if got := slices.Sorted(maps.Keys(v.tree)); !slices.Equal(got, []string{"a.go", "sub/b.go"}) {
		t.Errorf("the copy holds %q", got)
	}
	shut(t, v)
	wantStrays(t, strays())
}

// An agent with its shell may write all of its copy, and a clone is read-only.
func TestAWritableCopyIsNotCloned(t *testing.T) {
	t.Parallel()
	ws, root := fakeCanonical(t, map[string]string{"a.go": asWritten})
	ws.writable = true
	ws.clone = func(string, string) error { t.Error("cloned"); return errors.New("no") }
	v, _ := viewOf(t, ws, root)
	if err := os.WriteFile(filepath.Join(v.cwd, "a.go"), []byte(strings.ToUpper(asWritten)), 0o600); err != nil {
		t.Errorf("the agent cannot write its copy: %v", err)
	}
}

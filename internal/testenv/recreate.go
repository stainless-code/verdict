package testenv

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// Recreate swaps a new file or directory in at path for the one there, with the
// same content: the removal frees the original's inode number, which ext4 gives
// to the next file made, so a check that only remembered that number passes the
// new one. A check is safe while it holds the original open, and on Linux
// Recreate fails the test unless this process does: tmpfs hands no number out
// twice, so there the refusal alone proves nothing. It changes entries other
// processes may have open, so it is for unix tests, and it needs the test
// goroutine.
func Recreate(t *testing.T, path string) {
	t.Helper()
	was, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" && !holds(t, was) {
		t.Errorf("%s is not held open, so a file made since can have its inode number", path)
	}
	if was.IsDir() {
		recreateDir(t, path, was.Mode().Perm())
		return
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// path is the test's own file, written back as it was.
	if err := os.WriteFile(filepath.Clean(path), body, was.Mode().Perm()); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
}

// asideMode is the mode of the directory entries wait in.
const asideMode = 0o700

// recreateDir moves what dir holds aside, so that only dir itself is removed
// and made again, then moves it back.
func recreateDir(t *testing.T, dir string, mode fs.FileMode) {
	t.Helper()
	aside := dir + ".aside"
	if err := os.Mkdir(aside, asideMode); err != nil {
		t.Fatal(err)
	}
	move(t, dir, aside)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, mode); err != nil {
		t.Fatal(err)
	}
	move(t, aside, dir)
	if err := os.Remove(aside); err != nil {
		t.Fatal(err)
	}
}

// move renames every entry of from into to.
func move(t *testing.T, from, to string) {
	t.Helper()
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
}

// holds reports whether one of this process's descriptors is the file info
// describes. That file is still at its path, so its number is its own.
func holds(t *testing.T, info fs.FileInfo) bool {
	t.Helper()
	const fds = "/proc/self/fd"
	entries, err := os.ReadDir(fds)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		// A descriptor closed since the listing is not one that holds it.
		if open, err := os.Stat(filepath.Join(fds, e.Name())); err == nil && os.SameFile(open, info) {
			return true
		}
	}
	return false
}

package readcommon

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type home struct {
	root string
	file string
	dir  string
}

func newHome(t *testing.T) home {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("not a bundle home\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "one.json"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home{root: root, file: file, dir: dir}
}

func TestStoreEntriesAbsentHomeIsEmpty(t *testing.T) {
	absent := filepath.Join(newHome(t).root, "absent")
	if entries, err := StoreEntries(absent); err != nil || entries != nil {
		t.Fatalf("absent home = (%v, %v); want (nil, nil)", entries, err)
	}
}

func TestStoreEntriesRefusesARegularFile(t *testing.T) {
	file := newHome(t).file
	entries, err := StoreEntries(file)
	want := "bundle store " + file + " is not a directory (move the file aside and re-fetch to rebuild the store)"
	if err == nil || err.Error() != want {
		t.Fatalf("regular file = (%v, %q); want (%v, %q)", entries, err, nil, want)
	}
}

// TestStoreEntriesRefusesAFileWhoseReadDirAnswers pins the Windows shape: a
// regular file opened as a directory reports [fs.ErrNotExist], so a ReadDir
// that answers instead of failing must still not read as a store.
func TestStoreEntriesRefusesAFileWhoseReadDirAnswers(t *testing.T) {
	file := newHome(t).file
	ghost := func(string) ([]os.DirEntry, error) { return []os.DirEntry{fakeEntry("ghost")}, nil }
	entries, err := storeEntries(file, os.Stat, ghost)
	want := "bundle store " + file + " is not a directory (move the file aside and re-fetch to rebuild the store)"
	if err == nil || err.Error() != want {
		t.Fatalf("regular file with a willing ReadDir = (%v, %q); want (%v, %q)", entries, err, nil, want)
	}
}

func TestStoreEntriesListsADirectory(t *testing.T) {
	dir := newHome(t).dir
	entries, err := StoreEntries(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "one.json" {
		t.Fatalf("listed home = (%v, %v); want the one file", entries, err)
	}
}

func TestStoreEntriesRefusesAnUnlistableHome(t *testing.T) {
	locked := unlistableHome(t, newHome(t).root)
	entries, err := StoreEntries(locked)
	if err == nil || !strings.Contains(err.Error(), "bundle store "+locked+" is unreadable") {
		t.Fatalf("unlistable home = (%v, %v); want one unreadable sentence naming it", entries, err)
	}
}

func TestStoreEntriesRefusesAHomeItCannotStat(t *testing.T) {
	locked := unlistableHome(t, newHome(t).root)
	if entries, err := StoreEntries(filepath.Join(locked, "child")); err == nil {
		t.Fatalf("home under an unreadable parent = (%v, nil); want the stat error", entries)
	}
}

func unlistableHome(t *testing.T, root string) string {
	t.Helper()
	skipUnwritable(t)
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o755); err != nil {
			t.Logf("restore mode: %v", err)
		}
	})
	return locked
}

type fakeEntry string

func (f fakeEntry) Name() string               { return string(f) }
func (f fakeEntry) IsDir() bool                { return false }
func (f fakeEntry) Type() fs.FileMode          { return 0 }
func (f fakeEntry) Info() (fs.FileInfo, error) { return nil, fs.ErrNotExist }

// skipUnwritable skips the permission cases where a mode bit stops nothing:
// Windows has no POSIX mode, and root reads a 0o000 directory.
func skipUnwritable(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("chmod does not deny a listing on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root lists a 0o000 directory")
	}
}

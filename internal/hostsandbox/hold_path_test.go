package hostsandbox

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestHoldTakesATrailingSeparator proves a directory spelled with one is held
// as that directory.
func TestHoldTakesATrailingSeparator(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "dir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	want, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	held, err := Hold(dir + string(filepath.Separator))
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if !SameFile(held.Info, want) {
		t.Errorf("held %s, want %s", held.Info.Name(), dir)
	}
}

// TestSameFileIsFalseForNothing proves a missing side matches nothing.
func TestSameFileIsFalseForNothing(t *testing.T) {
	t.Parallel()
	info, err := os.Lstat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]fs.FileInfo{{nil, info}, {info, nil}, {nil, nil}} {
		if SameFile(pair[0], pair[1]) {
			t.Errorf("SameFile(%v, %v) = true", pair[0], pair[1])
		}
	}
}

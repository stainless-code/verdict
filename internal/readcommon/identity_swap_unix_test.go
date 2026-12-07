//go:build unix

package readcommon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// TestOpenDirectoryInRefusesAComponentMadeAgain proves the directory opened is
// the one checked. It is not parallel: it replaces the seam every confined
// directory open passes through.
func TestOpenDirectoryInRefusesAComponentMadeAgain(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	restore := directoryOpening
	t.Cleanup(func() { directoryOpening = restore })
	directoryOpening = func(string) { testenv.Recreate(t, filepath.Join(base, "dir")) }
	dir, err := OpenDirectoryIn(root, "dir")
	if err == nil {
		_ = dir.Close()
	}
	if !errors.Is(err, ErrSymlinkPath) {
		t.Errorf("OpenDirectoryIn = %v, want the new directory refused", err)
	}
}

// TestOpenParentRefusesAParentMadeAgain proves the parent opened is the one the
// walk checked.
func TestOpenParentRefusesAParentMadeAgain(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(base, "parent")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	root, _, err := OpenParentWith(filepath.Join(parent, "leaf"), func(dir string) (*os.Root, error) {
		testenv.Recreate(t, parent)
		return os.OpenRoot(dir)
	})
	if err == nil {
		_ = root.Close()
	}
	if !errors.Is(err, ErrSymlinkPath) {
		t.Errorf("OpenParentWith = %v, want the new parent refused", err)
	}
}

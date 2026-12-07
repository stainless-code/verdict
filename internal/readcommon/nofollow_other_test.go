//go:build !unix

package readcommon

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenNoFollowInRefusesALinkToTheFileItSaw swaps the leaf, between its
// lstat and its open, for a link to that very file: the opened file is the one
// seen, and only the name shows the link. It is not parallel: it replaces the
// seam every such open passes through.
func TestOpenNoFollowInRefusesALinkToTheFileItSaw(t *testing.T) {
	dir := t.TempDir()
	leaf, moved := filepath.Join(dir, "leaf"), filepath.Join(dir, "moved")
	if err := os.WriteFile(leaf, []byte("leaf"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	restore := noFollowOpening
	t.Cleanup(func() { noFollowOpening = restore })
	noFollowOpening = func() { linkTo(t, leaf, moved) }
	f, err := OpenNoFollowIn(root, "leaf")
	if err == nil {
		_ = f.Close()
	}
	if !errors.Is(err, ErrSymlinkPath) {
		t.Errorf("OpenNoFollowIn = %v, want %v", err, ErrSymlinkPath)
	}
}

// linkTo moves the file at leaf to moved and leaves a link to it in its place.
func linkTo(t *testing.T, leaf, moved string) {
	t.Helper()
	if err := os.Rename(leaf, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(moved), leaf); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
}

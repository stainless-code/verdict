package readcommon_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

// TestOpenNoFollowInRefusesALinkInsideTheRoot pins the refusal [os.Root] does
// not make itself: it follows a link that stays inside it, whatever the open
// flags say.
func TestOpenNoFollowInRefusesALinkInsideTheRoot(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "target"), []byte("target"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	f, err := readcommon.OpenNoFollowIn(root, "link")
	if err == nil {
		raw, rerr := io.ReadAll(f)
		_ = f.Close()
		t.Fatalf("OpenNoFollowIn opened the link and read %q (%v)", raw, rerr)
	}
	if !errors.Is(err, readcommon.ErrSymlinkPath) {
		t.Errorf("OpenNoFollowIn = %v, want %v", err, readcommon.ErrSymlinkPath)
	}
	f, err = readcommon.OpenNoFollowIn(root, "target")
	if err != nil {
		t.Fatalf("OpenNoFollowIn of the file itself = %v", err)
	}
	_ = f.Close()
}

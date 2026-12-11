//go:build !windows

package atomic_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/atomic"
)

func checkStoreMode(t *testing.T, fi os.FileInfo) {
	t.Helper()
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %o; want 644", fi.Mode().Perm())
	}
}

func checkSidecarMode(t *testing.T, fi os.FileInfo) {
	t.Helper()
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o; want 600", fi.Mode().Perm())
	}
}

func checkPayloadMode(t *testing.T, fi os.FileInfo) {
	t.Helper()
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("mode = %o; want 755", fi.Mode().Perm())
	}
}

func seedWriteFailure(t *testing.T) (path string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission gate does not fail for root")
	}
	dir := t.TempDir()
	path = filepath.Join(dir, "store.json")
	if err := atomic.WriteFile(path, []byte("original\n")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Errorf("restore perms: %v", err)
		}
	})
	return path
}

//go:build unix

package query

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// TestRegistryRefusesADirectoryMadeAgain proves the registry directory opened
// is the one checked. It is not parallel: it replaces the seam every registry
// open passes through.
func TestRegistryRefusesADirectoryMadeAgain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	restore := identityTaken
	t.Cleanup(func() { identityTaken = restore })
	identityTaken = func(at string) { testenv.Recreate(t, at) }
	root, _, err := openRegistryParent(filepath.Join(dir, "registry.json"))
	if err == nil {
		_ = root.Close()
	}
	if !errors.Is(err, errUnsafeRegistryDirectory) {
		t.Errorf("openRegistryParent = %v, want the new directory refused", err)
	}
}

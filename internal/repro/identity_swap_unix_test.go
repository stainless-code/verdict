//go:build unix

package repro

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// TestReadRefusesAReproductionMadeAgain proves the file read is the one
// checked. It is not parallel: it replaces the seam every read passes through.
func TestReadRefusesAReproductionMadeAgain(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "repro.sh"), []byte("true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	restore := identityTaken
	t.Cleanup(func() { identityTaken = restore })
	identityTaken = func(at string) { testenv.Recreate(t, at) }
	raw, err := read(root, "repro.sh")
	if _, refused := errors.AsType[invalid](err); !refused {
		t.Errorf("read = %q, %v, want the new file refused", raw, err)
	}
}

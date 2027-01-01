package contenttree

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

const takenPath = ".verdict/.gitignore"

// Two paths of the index can be one name on the disk, so each file of a copy
// has to be new.
func TestAKeptFileOfACopyIsNew(t *testing.T) {
	t.Parallel()
	requireNew(t, func(t *testing.T, dest string) error {
		t.Helper()
		g := Git{Cmdr: coreexec.Runner{}, Root: dest}
		return g.restore(t.Context(), []entry{{path: takenPath, mode: "100644", id: "0"}}, dest)
	})
}

func TestAFileInPlaceOfALinkIsNew(t *testing.T) {
	t.Parallel()
	requireNew(t, func(_ *testing.T, dest string) error {
		return writeFile(filepath.Join(dest, filepath.FromSlash(takenPath)), []byte("new"), false)
	})
}

func requireNew(t *testing.T, write func(t *testing.T, dest string) error) {
	t.Helper()
	for what, plant := range map[string]func(other, to string) error{"link": os.Symlink, "file": os.Link} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			dest, other := takenName(t, plant)
			if err := write(t, dest); err == nil {
				t.Error("it wrote to a name that is taken")
			}
			requireOld(t, other)
		})
	}
}

func requireOld(t *testing.T, file string) {
	t.Helper()
	if body, err := os.ReadFile(file); err != nil || string(body) != "old" {
		t.Errorf("the other file holds %q (%v)", body, err)
	}
}

func takenName(t *testing.T, plant func(other, to string) error) (dest, other string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dest, other = filepath.Join(dir, "dest"), filepath.Join(dir, "other")
	to := filepath.Join(dest, filepath.FromSlash(takenPath))
	if err := errors.Join(os.WriteFile(other, []byte("old"), 0o600), os.MkdirAll(filepath.Dir(to), 0o700)); err != nil {
		t.Fatal(err)
	}
	if err := plant(other, to); err != nil {
		t.Skipf("not possible here: %v", err)
	}
	return dest, other
}

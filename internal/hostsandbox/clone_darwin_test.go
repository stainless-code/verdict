package hostsandbox

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// cloned is a folder with a read-only file in a read-only one, and its clone.
func cloned(t *testing.T, name string, at time.Time) (from, to string) {
	t.Helper()
	from, to = filepath.Join(t.TempDir(), "from"), filepath.Join(t.TempDir(), "to")
	sub := filepath.Dir(name)
	must(t, os.MkdirAll(filepath.Join(from, sub), 0o700))
	must(t, os.WriteFile(filepath.Join(from, name), []byte("original"), 0o400))
	must(t, os.Chtimes(filepath.Join(from, name), at, at))
	must(t, os.Chmod(filepath.Join(from, sub), 0o500))
	t.Cleanup(func() {
		_ = os.Chmod(filepath.Join(from, sub), 0o700) //nolint:errcheck // for the removal
		_ = os.Chmod(filepath.Join(to, sub), 0o700)   //nolint:errcheck // likewise
	})
	err := CloneDir(from, to)
	if errors.Is(err, syscall.ENOTSUP) {
		t.Skipf("this disk cannot clone: %v", err)
	}
	must(t, err)
	return from, to
}

func TestCloneDirCopiesWhatIsInAFolder(t *testing.T) {
	t.Parallel()
	name, at := filepath.Join("sub", "a.go"), time.Date(2026, 5, 4, 3, 2, 1, 7000, time.UTC)
	from, to := cloned(t, name, at)
	requireHolds(t, filepath.Join(to, name), "original")
	info, err := os.Lstat(filepath.Join(to, name))
	must(t, err)
	folder, err := os.Lstat(filepath.Join(to, "sub"))
	must(t, err)
	if info.Mode() != 0o400 || !info.ModTime().Equal(at) || folder.Mode().Perm() != 0o500 {
		t.Errorf("mode %v, time %v, in a folder of %v; want 0400, %v and 0500", info.Mode(), info.ModTime(), folder.Mode(), at)
	}
	if err := CloneDir(from, to); !errors.Is(err, fs.ErrExist) {
		t.Errorf("over an existing folder: %v, want %v", err, fs.ErrExist)
	}
}

func TestWhatACloneGetsIsNotInTheFirstFolder(t *testing.T) {
	t.Parallel()
	name := filepath.Join("sub", "a.go")
	from, to := cloned(t, name, time.Now())
	must(t, os.Chmod(filepath.Join(to, name), 0o600))
	must(t, os.WriteFile(filepath.Join(to, name), []byte("changed!"), 0o600))
	requireHolds(t, filepath.Join(from, name), "original")
}

func requireHolds(t *testing.T, name, want string) {
	t.Helper()
	if raw, err := os.ReadFile(name); err != nil || string(raw) != want {
		t.Errorf("%s holds %q, %v; want %q", name, raw, err, want)
	}
}

func TestCloneDirFollowsNoLink(t *testing.T) {
	t.Parallel()
	folder, link, to := filepath.Join(t.TempDir(), "real"), filepath.Join(t.TempDir(), "link"), filepath.Join(t.TempDir(), "to")
	must(t, os.Mkdir(folder, 0o700))
	must(t, os.WriteFile(filepath.Join(folder, "a.go"), nil, 0o600))
	must(t, os.Symlink(folder, link))
	if err := CloneDir(link, to); err != nil {
		return
	}
	if info, err := os.Lstat(to); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("a clone of what the link leads to: %v, %v", info, err)
	}
}

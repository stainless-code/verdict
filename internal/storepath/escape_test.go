package storepath_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
)

// linkTo links name to target, skipping where the platform makes no links.
func linkTo(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
}

func dirs(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// under joins name to root as a caller's own string would: nothing is cleaned,
// so a ".." reaches the kernel after whatever stands before it.
func under(root, name string) string {
	return root + string(filepath.Separator) + filepath.FromSlash(name)
}

// requireUntouched fails when outside holds anything but its seeded file.
func requireUntouched(t *testing.T, outside string) {
	t.Helper()
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	raw, err := os.ReadFile(filepath.Join(outside, "file"))
	if len(names) != 2 || err != nil || string(raw) != "kept" {
		t.Errorf("outside the repository = %v, file = %q (%v), want sub and the seeded file", names, raw, err)
	}
}

// pastALink builds a repository whose store holds a link out of it, so that
// `.verdict/state/link/..` is the outside directory to the kernel and the state
// directory to a cleaned path.
func pastALink(t *testing.T) (root, outside string) {
	t.Helper()
	root, outside = t.TempDir(), t.TempDir()
	dirs(t, filepath.Join(root, ".verdict", "state"), filepath.Join(outside, "sub"))
	if err := os.WriteFile(filepath.Join(outside, "file"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkTo(t, filepath.Join(outside, "sub"), filepath.Join(root, ".verdict", "state", "link"))
	return root, outside
}

func release(unlock func(), err error) error {
	if err == nil {
		unlock()
	}
	return err
}

// TestDotDotPastALinkNeverLeavesTheRepository runs every entry point over a
// path whose ".." the kernel applies after following a link.
func TestDotDotPastALinkNeverLeavesTheRepository(t *testing.T) {
	t.Parallel()
	const at = ".verdict/state/link/../"
	data := []byte("escaped")
	for name, write := range map[string]func(root string) error{
		"Check":     func(root string) error { return storepath.Check(under(root, at+"file")) },
		"CheckDir":  func(root string) error { return storepath.CheckDir(under(root, at+"new")) },
		"CheckFile": func(root string) error { return storepath.CheckFile(under(root, at+"file")) },
		"CheckTail": func(root string) error { return storepath.CheckTail(under(root, at+"key/file"), 3) },
		"MkdirAll":  func(root string) error { return storepath.MkdirAll(under(root, at+"new"), 0o755) },
		"Remove":    func(root string) error { return storepath.Remove(under(root, at+"file")) },
		"RemoveAll": func(root string) error { return storepath.RemoveAll(under(root, at+"file")) },
		"WriteFile": func(root string) error { return atomic.WriteFile(under(root, at+"file"), data) },
		"WriteThrough": func(root string) error {
			return atomic.WriteThrough(under(root, at+"file"), data, 0o600)
		},
		"Replace onto": func(root string) error {
			from := under(root, "staged")
			if err := os.WriteFile(from, data, 0o600); err != nil {
				return err
			}
			return atomic.Replace(from, under(root, at+"file"))
		},
		"Replace from": func(root string) error {
			return atomic.Replace(under(root, at+"file"), under(root, "taken"))
		},
		"Acquire": func(root string) error {
			return release(storelock.Acquire(under(root, at+"store"), storelock.DefaultWait))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, outside := pastALink(t)
			if err := write(root); err == nil {
				t.Errorf("%s accepted %s", name, at)
			}
			requireUntouched(t, outside)
		})
	}
}

// TestDotDotThroughAConfinedRootIsRefused covers the root-relative writers: a
// root keeps a link inside the repository, but not inside the store.
func TestDotDotThroughAConfinedRootIsRefused(t *testing.T) {
	t.Parallel()
	const name = ".verdict/state/link/../file"
	data := []byte("escaped")
	for kind, write := range map[string]func(*os.Root) error{
		"WriteFileIn": func(r *os.Root) error { return atomic.WriteFileIn(r, name, data) },
		"WriteFileModeInAt": func(r *os.Root) error {
			return atomic.WriteFileModeInAt(r, name, data, 0o600, time.Unix(0, 0))
		},
		"CreateFileModeIn": func(r *os.Root) error {
			_, err := atomic.CreateFileModeIn(r, name, data, 0o600)
			return err
		},
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			root, confined := linkedInside(t)
			requireClimbRefused(t, kind, write(confined), filepath.Join(root, "src", "file"))
		})
	}
}

func requireClimbRefused(t *testing.T, kind string, err error, outside string) {
	t.Helper()
	if !errors.Is(err, storepath.ErrClimbs) {
		t.Errorf("%s = %v, want the dot-dot refusal", kind, err)
	}
	if _, err := os.Lstat(outside); err == nil {
		t.Error("a file landed outside the store")
	}
}

// linkedInside builds a repository whose store holds a link to another of its
// own directories, and opens a root on it.
func linkedInside(t *testing.T) (string, *os.Root) {
	t.Helper()
	root := t.TempDir()
	dirs(t, filepath.Join(root, ".verdict", "state"), filepath.Join(root, "src", "sub"))
	linkTo(t, filepath.Join("..", "..", "src", "sub"), filepath.Join(root, ".verdict", "state", "link"))
	confined, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := confined.Close(); err != nil {
			t.Error(err)
		}
	})
	return root, confined
}

// TestDotDotBelowTheStoreIsRefused pins the rule where no link stands yet:
// verdict builds no such path.
func TestDotDotBelowTheStoreIsRefused(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dirs(t, filepath.Join(root, ".verdict", "state", "42"))
	for _, name := range []string{".verdict/state/42/../file", ".verdict/..", ".verdict/bin/../file"} {
		if err := storepath.Check(under(root, name)); !errors.Is(err, storepath.ErrClimbs) {
			t.Errorf("Check(%s) = %v, want the dot-dot refusal", name, err)
		}
	}
	// Above the store a ".." is the caller's: the look follows the same way
	// the kernel will.
	if err := storepath.Check(under(root, "x/../.verdict/state/42/file")); err != nil {
		t.Errorf("Check with a dot-dot above the store = %v, want nil", err)
	}
}

// TestTheInstallExemptionNeverClimbsOut keeps `.verdict/bin/..` from reaching
// a store under a linked `.verdict`.
func TestTheInstallExemptionNeverClimbsOut(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	dirs(t, filepath.Join(outside, "bin"))
	linkTo(t, outside, filepath.Join(root, ".verdict"))
	if err := storepath.MkdirAll(under(root, ".verdict/bin/../state/42"), 0o755); err == nil {
		t.Error("MkdirAll accepted .verdict/bin/..")
	}
	if _, err := os.Lstat(filepath.Join(outside, "state")); err == nil {
		t.Error("a state directory was made outside the repository")
	}
}

// TestARepositoryUnderAnInstallDirectoryIsStillChecked keeps an outer
// `.verdict/bin` from exempting the store of a repository below it.
func TestARepositoryUnderAnInstallDirectoryIsStillChecked(t *testing.T) {
	t.Parallel()
	base, outside := t.TempDir(), t.TempDir()
	repo := filepath.Join(base, ".verdict", "bin", "repo")
	dirs(t, repo)
	linkTo(t, outside, filepath.Join(repo, ".verdict"))
	err := storepath.MkdirAll(filepath.Join(repo, ".verdict", "state", "42"), 0o755)
	if !errors.Is(err, storepath.ErrLinked) {
		t.Errorf("MkdirAll = %v, want the link refusal", err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "state")); err == nil {
		t.Error("a state directory was made outside the repository")
	}
}

// TestTheInstallDirectoryMayBeLinked keeps the exemption itself: an operator
// may link `~/.verdict`, and Windows matches the directory in any case.
func TestTheInstallDirectoryMayBeLinked(t *testing.T) {
	t.Parallel()
	home, outside := t.TempDir(), t.TempDir()
	dirs(t, filepath.Join(outside, "bin"))
	linkTo(t, outside, filepath.Join(home, ".verdict"))
	for _, name := range []string{".verdict/bin", ".verdict/bin/verdict"} {
		if err := storepath.Check(under(home, name)); err != nil {
			t.Errorf("Check(%s) = %v, want the install directory exempt", name, err)
		}
	}
	err := storepath.Check(under(home, ".verdict/BIN/verdict"))
	if exempt := runtime.GOOS == "windows"; exempt != (err == nil) {
		t.Errorf("Check(.verdict/BIN) = %v, want exempt = %v", err, exempt)
	}
}

// TestAWriteStagesBesideItsTargetAsTheKernelSeesIt keeps the temp file out of
// the directory a cleaned path would name.
func TestAWriteStagesBesideItsTargetAsTheKernelSeesIt(t *testing.T) {
	t.Parallel()
	near, far := t.TempDir(), t.TempDir()
	dirs(t, filepath.Join(far, "inner"), filepath.Join(far, "repo", ".verdict"))
	linkTo(t, filepath.Join(far, "inner"), filepath.Join(near, "link"))
	if runtime.GOOS == "windows" {
		t.Skip("windows resolves .. before it follows a link")
	}
	if err := atomic.WriteFile(under(near, "link/../repo/.verdict/file"), []byte("kept")); err != nil {
		t.Fatalf("WriteFile = %v, want it written beside the target", err)
	}
	if _, err := os.Stat(filepath.Join(far, "repo", ".verdict", "file")); err != nil {
		t.Error(err)
	}
}

// TestDotDotInTheCheckedTailIsRefusedOutsideTheStore pins CheckTail for the
// journal, whose path holds no `.verdict`: a ".." among the elements it looks
// at is refused.
func TestDotDotInTheCheckedTailIsRefusedOutsideTheStore(t *testing.T) {
	t.Parallel()
	root, outside := pastALink(t)
	dirs(t, filepath.Join(root, "journal"))
	linkTo(t, outside, filepath.Join(root, "journal", "link"))
	for _, name := range []string{"journal/link/../x/y", "journal/link/../../.."} {
		if err := storepath.CheckTail(under(root, name), 3); !errors.Is(err, storepath.ErrClimbs) {
			t.Errorf("CheckTail(%s, 3) = %v, want the dot-dot refusal", name, err)
		}
	}
}

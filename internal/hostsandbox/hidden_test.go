//go:build unix

package hostsandbox

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// namedAt is the hidden file h takes the file at path for.
func namedAt(t *testing.T, h *Hidden, path string) string {
	t.Helper()
	info, err := os.Lstat(path)
	must(t, err)
	got, err := h.named(info)
	must(t, err)
	return got
}

// TestHiddenKnowsItsFilesUnderOtherNames proves a hidden file is known after it
// is moved out, one written since by a second name, and the agent's own login
// not at all.
func TestHiddenKnowsItsFilesUnderOtherNames(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "store/deep/key", "store/login", "plain")
	at := func(name string) string { return filepath.Join(home, name) }
	hidden, err := NewHidden([]string{at("store"), at("absent")}, func(path string) bool {
		return path == at("store/login")
	})
	must(t, err)
	must(t, os.Rename(at("store/deep/key"), at("moved")))
	must(t, os.Rename(at("store/deep"), at("moved-dir")))
	must(t, os.WriteFile(at("store/later"), nil, 0o600))
	must(t, os.Link(at("store/later"), at("linked")))
	for name, want := range map[string]string{
		"moved": at("store/deep/key"), "moved-dir": at("store/deep"), "linked": at("store/later"),
		"plain": "", "store/login": "",
	} {
		if got := namedAt(t, hidden, at(name)); got != want {
			t.Errorf("%s is taken for %q, want %q", name, got, want)
		}
	}
}

// TestHiddenKnowsADirectoryAboveItsFilesAwayFromItsPath proves a directory on
// the way to a location is allowed only where it is, as the masks below it are
// by path.
func TestHiddenKnowsADirectoryAboveItsFilesAwayFromItsPath(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "a/b/key", "other/file")
	at := func(name string) string { return filepath.Join(home, name) }
	hidden, err := NewHidden([]string{at("a/b/key")}, nil)
	must(t, err)
	for _, name := range []string{"a", "a/b", "other"} {
		if got := shownAt(t, hidden, at(name), at(name)); got != "" {
			t.Errorf("%s at its own path shows %q, want nothing", name, got)
		}
	}
	want := at("a") + ", which holds a credential path,"
	if got := shownAt(t, hidden, at("a"), at("other")); got != want {
		t.Errorf("a at another path shows %q, want %q", got, want)
	}
}

// shownAt is what h takes the file at path, mounted at point, to show.
func shownAt(t *testing.T, h *Hidden, path, point string) string {
	t.Helper()
	info, err := os.Lstat(path)
	must(t, err)
	got, err := h.shows(info, point)
	must(t, err)
	return got
}

// TestHiddenAndViewRefuseAStoreTheyCannotInspect proves a directory that lists
// but cannot be searched fails closed: a link out of it may already exist.
func TestHiddenAndViewRefuseAStoreTheyCannotInspect(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root searches any directory")
	}
	home := viewHome(t, "store/sub/key")
	store, sub := filepath.Join(home, "store"), filepath.Join(home, "store", "sub")
	must(t, os.Link(filepath.Join(sub, "key"), filepath.Join(home, "notes")))
	must(t, os.Chmod(sub, 0o400))
	t.Cleanup(func() { must(t, os.Chmod(sub, 0o700)) })

	if _, err := NewHidden([]string{store}, nil); err == nil || !strings.Contains(err.Error(), "make it readable") {
		t.Errorf("NewHidden = %v, want a refusal", err)
	}
	view, err := NewView([]string{store}, []string{home}, nil, nil)
	must(t, err)
	if _, err := view.Mounts(); err == nil || !strings.Contains(err.Error(), "cannot check") {
		t.Errorf("Mounts = %v, want a refusal", err)
	}
}

// TestOnlyADirectoryThisUserCannotWriteIsPassedOver proves a closed directory
// is skipped by whether this user can write it, not by who owns it: /var/tmp is
// root's, and everyone's to write.
func TestOnlyADirectoryThisUserCannotWriteIsPassedOver(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory, so there is none it cannot write")
	}
	const shared, system = "/var/tmp", "/usr"
	needsAnothers(t, shared, true)
	needsAnothers(t, system, false)
	if err := unseen(shared, fs.ErrPermission); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("another user's directory this one can write: err = %v, want it kept", err)
	}
	if err := unseen(system, fs.ErrPermission); err != nil {
		t.Errorf("a directory this user cannot write: err = %v, want it passed over", err)
	}
}

// needsAnothers skips the test unless dir is a directory of another user that
// this one can write, or cannot, as writes says.
func needsAnothers(t *testing.T, dir string, writes bool) {
	t.Helper()
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		t.Skipf("%s is not a directory here (%v)", dir, err)
	}
	if owned(info) {
		t.Skipf("this user owns %s here", dir)
	}
	const writeOK = 2
	if can := syscall.Access(dir, writeOK) == nil; can != writes {
		t.Skipf("this user can write %s: %t here, and the test needs %t", dir, can, writes)
	}
}

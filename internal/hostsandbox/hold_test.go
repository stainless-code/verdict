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

	"github.com/stainless-code/verdict/internal/testenv"
)

// TestNoHoldFollowsALink proves a link is never held as what it leads to: by
// path it is held itself, and below a root, which would follow it, refused.
func TestNoHoldFollowsALink(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "target", "dir/")
	for link, target := range map[string]string{"link": "target", "dirlink": "dir", "dangling": "gone", "out": "/usr"} {
		must(t, os.Symlink(target, filepath.Join(home, link)))
		held, err := Hold(filepath.Join(home, link))
		must(t, err)
		if held.Info.Mode()&fs.ModeSymlink == 0 {
			t.Errorf("%s: held mode = %v, want the link", link, held.Info.Mode())
		}
		held.Close()
	}
	root, err := os.OpenRoot(home)
	must(t, err)
	t.Cleanup(func() { must(t, root.Close()) })
	for _, link := range []string{"link", "dirlink", "dangling", "out"} {
		if held, err := HoldIn(root, link); !errors.Is(err, ErrNotItself) {
			held.Close()
			t.Errorf("HoldIn(%s) = %v, want ErrNotItself", link, err)
		}
	}
}

// TestGateKnowsItsHeldSourceFromAFileMadeSince proves the source a gate listed
// is not matched by one made after it was removed.
func TestGateKnowsItsHeldSourceFromAFileMadeSince(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "entry")
	entry, moved := filepath.Join(home, "entry"), filepath.Join(home, "moved")
	bind := planned(t, "--ro-bind-try", entry, entry)[0]
	testenv.Recreate(t, entry)
	// The new file is what the mount shows, and the path names yet another.
	must(t, os.Rename(entry, moved))
	must(t, os.WriteFile(entry, nil, 0o600))
	got, err := os.Lstat(moved)
	must(t, err)
	if bind.bound(got) {
		t.Error("a file made since the listing was taken as the listed one")
	}
}

// TestGateRefusesALinkWithTheListedNumber proves a link that has the inode
// number of the listed file, as one made after its removal can, is not it. The
// number is written into the listed stat, so this holds on any filesystem, and
// nothing else refuses: the path itself names nothing.
func TestGateRefusesALinkWithTheListedNumber(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "entry")
	entry, link := filepath.Join(home, "entry"), filepath.Join(home, "link")
	bind := planned(t, "--ro-bind-try", entry, entry)[0]
	must(t, os.Remove(entry))
	must(t, os.Symlink("elsewhere", link))
	got, err := os.Lstat(link)
	must(t, err)
	listed, ok1 := bind.held.Info.Sys().(*syscall.Stat_t)
	linked, ok2 := got.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 {
		t.Fatal("no unix stat")
	}
	listed.Dev, listed.Ino = linked.Dev, linked.Ino
	if !os.SameFile(got, bind.held.Info) {
		t.Fatal("the listed stat does not have the link's number")
	}
	if bind.bound(got) {
		t.Error("a link with the listed number was taken as the listed file")
	}
}

// TestGateRefusesASourceItCannotHold proves a launch whose source cannot be
// held does not start, a -try one included, while a -try source that is only
// gone still does.
func TestGateRefusesASourceItCannotHold(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "file")
	under := filepath.Join(home, "file", "x") // below a file: no open reaches it
	for _, option := range []string{ROBind, Bind, roBindTryOption} {
		gate, err := NewGate([]string{"bwrap", option, under, under, "--", "true"}, nil, nil, nil, Rules{})
		if err == nil {
			must(t, gate.Finish())
			t.Errorf("%s: a source that cannot be held was launched", option)
			continue
		}
		want := under + " cannot be held open while bubblewrap mounts it"
		if !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), "nothing ran") {
			t.Errorf("%s: err = %v, want %q and that nothing ran", option, err, want)
		}
	}
	gone := filepath.Join(home, "gone")
	gate, err := NewGate([]string{"bwrap", roBindTryOption, gone, gone, "--", "true"}, nil, nil, nil, Rules{})
	must(t, err)
	must(t, gate.Finish())
}

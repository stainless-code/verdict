//go:build unix

package hostsandbox

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// planned is the mounts a gate would check for args, their sources held as an
// armed one holds them.
func planned(t *testing.T, args ...string) []mount {
	t.Helper()
	mounts, _, err := mountsOfArgv(append([]string{"bwrap"}, args...))
	must(t, err)
	must(t, holdSources(mounts))
	t.Cleanup(func() { releaseSources(mounts) })
	return mounts
}

// TestGateChecksOnlyWhatNothingCovers proves a mount a later one covers is not
// looked for, and a link's target taken as an argument ends no options.
func TestGateChecksOnlyWhatNothingCovers(t *testing.T) {
	t.Parallel()
	mounts := planned(t, "--ro-bind", "/", "/", "--tmpfs", "/h/a", "--ro-bind-try", "/h/a/x", "/h/a/x",
		"--symlink", "--", "/h/a/l", "--tmpfs", "/h/a", "--", "--tmpfs", "/not-a-mount")
	var at []string
	for _, m := range mounts {
		at = append(at, m.at)
	}
	if want := []string{"/h/a"}; !slices.Equal(at, want) {
		t.Errorf("mounts at %v, want %v", at, want)
	}
}

// TestGateReadsTheOptionsThatBoundMemory pins that the capability dropped is
// not taken for a mount, which no sandbox would hold and every launch would be
// refused for, and that the mark is made while /dev can still be written.
func TestGateReadsTheOptionsThatBoundMemory(t *testing.T) {
	t.Parallel()
	args := []string{
		"--dev", "/dev", "--dev-bind", "/dev/full", "/dev/zero", "--unshare-ipc", "--cap-drop", "ALL",
		"--remount-ro", "/dev",
	}
	var at []string
	for _, m := range planned(t, args...) {
		at = append(at, m.at)
	}
	if want := []string{"/dev", "/dev/zero"}; !slices.Equal(at, want) {
		t.Errorf("mounts at %q, want %q", at, want)
	}
	g, err := NewGate(slices.Concat([]string{"bwrap"}, args, []string{"--", "true"}), nil, nil, nil)
	must(t, err)
	t.Cleanup(func() {
		if err := g.Finish(); err != nil {
			t.Error(err)
		}
	})
	want := "--cap-drop ALL --dir /dev/.verdict-gate --remount-ro /dev -- true"
	if got := strings.Join(g.Argv, " "); !strings.HasSuffix(got, want) {
		t.Errorf("argv = %q, want it to end %q", got, want)
	}
}

// TestGateRefusesAMountThatIsNotWherePlanned proves each way a finished sandbox
// differs from the plan is caught: a mount that moved with a renamed ancestor,
// one that is not the filesystem asked for, and a bind of something else.
func TestGateRefusesAMountThatIsNotWherePlanned(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "entry", "secret")
	entry := filepath.Join(home, "entry")
	tmpfs := planned(t, "--tmpfs", home)[0]
	bind := planned(t, "--ro-bind-try", entry, entry)[0]
	// A root of "" reads the host itself, so the entry is what was bound.
	for name, tc := range map[string]struct {
		table map[string][]string
		m     mount
		want  bool
	}{
		"tmpfs in place":       {m: tmpfs, table: map[string][]string{home: {"ext4", "tmpfs"}}, want: true},
		"tmpfs moved":          {m: tmpfs, table: map[string][]string{home + ".old": {"tmpfs"}}},
		"not a tmpfs":          {m: tmpfs, table: map[string][]string{home: {"ext4"}}},
		"entry as listed":      {m: bind, table: map[string][]string{entry: {"ext4"}}, want: true},
		"entry gone unmounted": {m: bind, table: map[string][]string{}, want: true},
	} {
		if got := tc.m.holds("", tc.table); got != tc.want {
			t.Errorf("%s: holds = %v, want %v", name, got, tc.want)
		}
	}
	must(t, os.Remove(entry))
	must(t, os.Symlink("secret", entry))
	if bind.holds("", map[string][]string{entry: {"ext4"}}) {
		t.Error("an entry that became a link was taken as listed")
	}
}

// TestMountTableUnescapesMountPoints pins the mountinfo fields read.
func TestMountTableUnescapesMountPoints(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "mountinfo")
	must(t, os.WriteFile(path, []byte("36 35 98:0 / /a\\040b rw,noatime master:1 - tmpfs none rw\n"), 0o600))
	table, err := mountTable(path)
	must(t, err)
	if got := table["/a b"]; !slices.Equal(got, []string{"tmpfs"}) {
		t.Errorf("table = %v", table)
	}
}

// TestUnmovedRefusesARelinkedLocation proves a credential path that now leads
// somewhere the sandbox was not planned for is refused.
func TestUnmovedRefusesARelinkedLocation(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "one/", "two/")
	link := filepath.Join(home, "store")
	must(t, os.Symlink("one", link))
	resolved := []string{filepath.Join(home, "one")}
	must(t, Unmoved([]string{link}, resolved))
	must(t, os.Remove(link))
	must(t, os.Symlink("two", link))
	if err := Unmoved([]string{link}, resolved); err == nil || !strings.Contains(err.Error(), link+" was relinked") {
		t.Errorf("err = %v, want the relink named", err)
	}
}

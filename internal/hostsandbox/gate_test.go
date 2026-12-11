//go:build unix

package hostsandbox

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func planned(t *testing.T, args ...string) []mount {
	t.Helper()
	mounts, _, err := mountsOfArgv(append([]string{"bwrap"}, args...))
	must(t, err)
	must(t, holdSources(mounts))
	t.Cleanup(func() { releaseSources(mounts) })
	return mounts
}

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
	g, err := NewGate(slices.Concat([]string{"bwrap"}, args, []string{"--", "true"}), nil, nil, nil, Rules{})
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

func TestGateFiltersEveryLaunch(t *testing.T) {
	t.Parallel()
	own, err := os.CreateTemp(t.TempDir(), "own")
	must(t, err)
	t.Cleanup(func() { _ = own.Close() })
	for _, rules := range []Rules{{}, {UnixSockets: true}, {CountedMemory: true}} {
		g, err := NewGate([]string{"bwrap", "--", "true"}, []*os.File{own}, nil, nil, rules)
		must(t, err)
		if got := strings.Join(g.Argv[:3], " "); got != "bwrap --seccomp 4" {
			t.Fatalf("argv starts %q, want the filter on the descriptor after the launch's own", got)
		}
		got, err := io.ReadAll(g.Files[1])
		must(t, err)
		if want := assembled(t, runtime.GOARCH, rules); !bytes.Equal(got, want) {
			t.Errorf("%+v: the launch loads %d bytes, want its rules' %d", rules, len(got), len(want))
		}
		must(t, g.Finish())
	}
	if _, err := NewGate([]string{"bwrap", "--seccomp", "9", "--", "true"}, nil, nil, nil, Rules{}); err == nil {
		t.Error("a launch with a filter of its own was held")
	}
}

func TestGateDropsEveryCapability(t *testing.T) {
	t.Parallel()
	for _, written := range [][]string{nil, {CapDrop, "CAP_SYS_ADMIN"}, {CapDrop, "ALL"}} {
		g, err := NewGate(slices.Concat([]string{"bwrap"}, written, []string{"--", "true"}), nil, nil, nil, Rules{})
		must(t, err)
		if got := strings.Count(strings.Join(g.Argv, " "), "--cap-drop ALL"); got != 1 {
			t.Errorf("%q is held as %q, want every capability dropped once", written, g.Argv)
		}
		must(t, g.Finish())
	}
}

func TestGateRefusesAMountThatIsNotWherePlanned(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "entry", "secret")
	entry := filepath.Join(home, "entry")
	tmpfs := planned(t, "--tmpfs", home)[0]
	bind := planned(t, "--ro-bind-try", entry, entry)[0]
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

func TestVanishedMountIsOnlyBubblewrapsReportOfAGonePath(t *testing.T) {
	t.Parallel()
	for output, want := range map[string]bool{
		"bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: Unable to mount source on destination: " +
			"No such file or directory\n": true,
		"bwrap: Can't mkdir /newroot/h: No such file or directory\n":                   false,
		"bwrap: Can't get type of source /h/x: No such file or directory\n":            false,
		"bwrap: No permissions to creating new namespace, likely because the kernel\n": false,
		"bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: Permission denied\n":    false,
		"cat: /h/notes: No such file or directory\n":                                   false,
		"": false,
	} {
		if got := VanishedMount(output); got != want {
			t.Errorf("VanishedMount(%q) = %v, want %v", output, got, want)
		}
	}
}

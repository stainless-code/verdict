//go:build unix

package hostsandbox

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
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

func TestMountTableReadsEveryMountPoint(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "mountinfo")
	for escaped, want := range map[string]string{
		`/a\040b`: "/a b", `/a\011b\012c\134d`: "/a\tb\nc\\d", "/a\rb": "/a\rb", "/a\vb\fc": "/a\vb\fc",
		`/Key\04010.00` + "\u202fAM.pem": "/Key 10.00\u202fAM.pem",
		"/client\u00a0keys/x":            "/client\u00a0keys/x", "/a\u0085b\u3000c": "/a\u0085b\u3000c",
	} {
		must(t, os.WriteFile(path, []byte("36 35 98:0 / "+escaped+" rw,noatime master:1 - tmpfs none rw\n"), 0o600))
		table, err := mountTable(path)
		must(t, err)
		if got := table[want]; !slices.Equal(got, []string{"tmpfs"}) {
			t.Errorf("%q is read as %q, want %q", escaped, table, want)
		}
	}
}

// An entry with such a name was taken for one that was gone, and what it
// showed was not looked at.
func TestGateChecksAnEntryWithAnUnusualName(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "client\u00a0keys", "store/key")
	entry := filepath.Join(home, "client\u00a0keys")
	hidden, err := NewHidden([]string{filepath.Join(home, "store")}, nil)
	must(t, err)
	proc := viewHome(t, "root/")
	must(t, os.MkdirAll(filepath.Join(proc, "root", home), 0o700))
	must(t, os.Link(filepath.Join(home, "store", "key"), filepath.Join(proc, "root", entry)))
	must(t, os.WriteFile(filepath.Join(proc, "mountinfo"), []byte("1 0 0:1 / "+entry+" ro - ext4 x ro\n"), 0o600))
	g := &Gate{hidden: hidden, mounts: planned(t, roBindTryOption, entry, entry)}
	if err := g.check(proc); err == nil {
		t.Error("an entry that shows a hidden file was let through unchecked")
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

// bwrapReports are the sentences that each bubblewrap printed when a path of
// the plan was gone, or another kind of file, by the time it was mounted:
// 0.4.1 (Debian 11, RHEL 9), 0.6.1 (Ubuntu 22.04), 0.8.0 (Debian 12), 0.9.0
// (Ubuntu 24.04), 0.11.0 (Debian 13, and 0.11.1 of Ubuntu 26.04) and 0.13.1.
// The key is a sentence, the value the path that it names.
func bwrapReports() map[string]map[string]string {
	old := map[string]string{
		"Can't create file at /h/a b.pem: Read-only file system":               "/h/a b.pem",
		"Can't create file at /h/dir: Is a directory":                          "/h/dir",
		"Can't mkdir parents for /h/none/gone.pem: Read-only file system":      "/h/none/gone.pem",
		"Can't mkdir parents for /h/file/gone.pem: Not a directory":            "/h/file/gone.pem",
		"Can't mkdir /h/none: Read-only file system":                           "/h/none",
		"Can't mkdir /h/file: Not a directory":                                 "/h/file",
		"Can't bind mount /oldroot/h/x on /newroot/h/x: " + unmounted + absent: "/h/x",
	}
	with := func(more map[string]string, less ...string) map[string]string {
		out := maps.Clone(old)
		maps.Copy(out, more)
		for _, sentence := range less {
			delete(out, sentence)
		}
		return out
	}
	table := map[string]string{
		`Can't bind mount /oldroot/h/x on /newroot/h/x: Unable to find "/newroot/h/x (deleted)" in mount table`: "/h/x",
	}
	return map[string]map[string]string{
		"0.4.1": with(map[string]string{"Can't bind mount /oldroot/h/x on /newroot/h/x: " + absent: "/h/x"},
			"Can't bind mount /oldroot/h/x on /newroot/h/x: "+unmounted+absent),
		"0.6.1": with(map[string]string{
			"Can't bind mount /oldroot/h/x on /newroot/h/x: Unable to find destination in mount table": "/h/x",
			"Can't bind mount /oldroot/h/x on /newroot/h/x: realpath(destination): " + absent:          "/h/x",
		}),
		"0.8.0": with(table), "0.9.0": with(table), "0.11.0": with(table),
		"0.13.1": {
			"Can't create file /h/a b.pem: Read-only file system":             "/h/a b.pem",
			"Can't create file /h/none: Read-only file system":                "/h/none",
			"Destination is not a file /h/dir":                                "/h/dir",
			"Destination is not a directory /h/file":                          "/h/file",
			"Can't mount on symlink destination /h/link":                      "/h/link",
			"Can't mkdir parents for /h/none/gone.pem: Read-only file system": "/h/none/gone.pem",
			"Can't mkdir parents for /h/file/gone.pem: Not a directory":       "/h/file/gone.pem",
			"Can't bind mount /h/a b on /h/a b: " + unmounted + absent:        "/h/a b",
		},
	}
}

const (
	unmounted = "Unable to mount source on destination: "
	absent    = "No such file or directory"
)

func TestEveryBubblewrapsReportOfAChangedPathIsAnotherTry(t *testing.T) {
	t.Parallel()
	for version, reports := range bwrapReports() {
		for sentence, want := range reports {
			assertReport(t, version, "bwrap: "+sentence+"\n", want)
			assertReport(t, version, "<3>bwrap: "+sentence+"\n", want)
		}
	}
}

func TestNoOtherReportIsAnotherTry(t *testing.T) {
	t.Parallel()
	for _, output := range []string{
		`bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: Unable to find "/newroot/h/x" in mount table`,
		"bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: Permission denied",
		"bwrap: Can't create file /h/x.pem: Permission denied",
		"bwrap: Can't create file at /h/x.pem: No space left on device",
		"bwrap: Can't mkdir /newroot/h: " + absent,
		"bwrap: Can't get type of source /h/x: " + absent,
		"bwrap: Can't find source path /h/x: " + absent,
		"bwrap: Can't make a file at /h/x.pem: Read-only file system",
		"bwrap: No permissions to creating new namespace, likely because the kernel",
		"cat: /h/notes: " + absent,
		"",
	} {
		assertReport(t, "any", output+"\n", "")
	}
}

func assertReport(t *testing.T, version, output, want string) {
	t.Helper()
	err := new(Gate).ended(output)
	churned, _ := errors.AsType[*ChurnError](err)
	if got := churned != nil; got != (want != "") || got && churned.path != want {
		t.Errorf("%s: ended(%q) = %v, want the path %q", version, output, err, want)
	}
	if err := (&Gate{started: true}).ended(output); err != nil {
		t.Errorf("%s: ended(%q) = %v once the command had started, want none", version, output, err)
	}
}

// TestOnlyAnEntryThatCameOrWentIsAnotherTry holds what bubblewrap mounted
// against the plan, for an entry changed while it did.
func TestOnlyAnEntryThatCameOrWentIsAnotherTry(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		meanwhile func(t *testing.T, home, entry string)
		option    string
		again     bool
	}{
		"deleted": {option: roBindTryOption, again: true, meanwhile: func(t *testing.T, _, entry string) {
			t.Helper()
			must(t, os.Remove(entry))
		}},
		"replaced": {option: roBindTryOption, again: true, meanwhile: func(t *testing.T, home, entry string) {
			t.Helper()
			must(t, os.Rename(filepath.Join(home, "other"), entry))
		}},
		"replaced by a link": {option: roBindTryOption, meanwhile: func(t *testing.T, _, entry string) {
			t.Helper()
			must(t, os.Remove(entry))
			must(t, os.Symlink("other", entry))
		}},
		"replaced by a key": {option: roBindTryOption, meanwhile: func(t *testing.T, home, entry string) {
			t.Helper()
			must(t, os.Rename(filepath.Join(home, "store", "key"), entry))
		}},
		"a bind that is no entry": {option: ROBind, meanwhile: func(t *testing.T, _, entry string) {
			t.Helper()
			must(t, os.Remove(entry))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := viewHome(t, "entry", "other", "store/key")
			entry := filepath.Join(home, "entry")
			hidden, err := NewHidden([]string{filepath.Join(home, "store")}, nil)
			must(t, err)
			// The sandbox shows a file that is neither the one planned nor the
			// one there now: the entry was changed twice.
			root := viewHome(t, "root/")
			shown := filepath.Join(root, entry)
			must(t, os.MkdirAll(filepath.Dir(shown), 0o700))
			must(t, os.WriteFile(shown, nil, 0o600))
			g := &Gate{hidden: hidden, mounts: planned(t, tc.option, entry, entry)}
			tc.meanwhile(t, home, entry)
			err = g.checkMount(&g.mounts[0], root, map[string][]string{entry: {"ext4"}})
			_, again := errors.AsType[*ChurnError](err)
			if err == nil || again != tc.again || !strings.Contains(err.Error(), entry) {
				t.Errorf("err = %v (another try: %v), want one naming %s, another try: %v", err, again, entry, tc.again)
			}
		})
	}
}

func TestALaterTryIsHeldToTheEarlierPlans(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "entry", "store/key")
	entry, key := filepath.Join(home, "entry"), filepath.Join(home, "store", "key")
	hidden, err := NewHidden([]string{filepath.Join(home, "store")}, nil)
	must(t, err)
	tries := new(Tries)
	first, _ := tries.Judge(hidden, func() error { return errors.New("relinked") })
	if shows, err := first.shows(lstat(t, key), entry); err != nil || shows == "" {
		t.Errorf("the first try does not know the key: %q, %v", shows, err)
	}
	must(t, os.Rename(key, entry))
	replanned, err := NewHidden([]string{filepath.Join(home, "store")}, nil)
	must(t, err)
	if shows, err := replanned.shows(lstat(t, entry), entry); err != nil || shows != "" {
		t.Fatalf("the second plan alone knows the moved key (%s, %v): this test proves nothing", shows, err)
	}
	second, unmoved := tries.Judge(replanned, nil)
	if shows, err := second.shows(lstat(t, entry), entry); err != nil || !strings.Contains(shows, key) {
		t.Errorf("shows = %q, %v; want the key the first try hid", shows, err)
	}
	if err := unmoved(); err == nil {
		t.Error("the first try's check of the credential paths no longer counts")
	}
}

func TestARefusalThatStandsGoesBeforeAnotherTry(t *testing.T) {
	t.Parallel()
	home := viewHome(t, "a", "b", "store/key")
	hidden, err := NewHidden([]string{filepath.Join(home, "store")}, nil)
	must(t, err)
	proc := viewHome(t, "root/")
	inside := filepath.Join(proc, "root", home)
	must(t, os.MkdirAll(inside, 0o700))
	must(t, os.WriteFile(filepath.Join(inside, "a"), nil, 0o600))
	a, b := filepath.Join(home, "a"), filepath.Join(home, "b")
	must(t, os.WriteFile(filepath.Join(proc, "mountinfo"),
		[]byte("1 0 0:1 / "+a+" ro - ext4 x ro\n2 0 0:1 / "+b+" ro - ext4 x ro\n"), 0o600))
	g := &Gate{hidden: hidden, mounts: planned(t, roBindTryOption, a, a, roBindTryOption, b, b)}
	must(t, os.Remove(a))
	must(t, os.Link(filepath.Join(home, "store", "key"), filepath.Join(inside, "b")))
	must(t, os.Remove(b))
	must(t, os.Rename(filepath.Join(home, "store", "key"), b))
	err = g.check(proc)
	if _, again := errors.AsType[*ChurnError](err); err == nil || again || !strings.Contains(err.Error(), b) {
		t.Errorf("err = %v, want the refusal of the key at %s, not another try for %s", err, b, a)
	}
}

func lstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	must(t, err)
	return info
}

func TestALaunchIsTriedAgainForSomeSeconds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		each, most time.Duration
		made       int
	}{
		{each: 40 * time.Millisecond, made: 14, most: 11 * time.Second},
		{each: 2 * time.Second, made: 5, most: 12 * time.Second},
		{each: 30 * time.Second, made: 3, most: 91 * time.Second}, // a slow machine gets a few at least
	} {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			made := triesThatTake(t, tc.each)
			if took := time.Since(start); made != tc.made || took > tc.most || took < triesFor {
				t.Errorf("%d tries of %v in %v, want %d in %v at most", made, tc.each, took, tc.made, tc.most)
			}
		})
	}
}

// triesThatTake counts the tries that a launch gets when each takes so long and
// fails.
func triesThatTake(t *testing.T, each time.Duration) (made int) {
	t.Helper()
	tries := new(Tries)
	var err error
	for again := true; again; again = tries.Again(t.Context(), err) {
		tries.Judge(nil, nil)
		time.Sleep(each)
		made++
		err = &policy{&ChurnError{path: "/h/x"}}
	}
	if want := fmt.Sprintf("in each of %d tries", made); !strings.Contains(err.Error(), want) {
		t.Errorf("%v does not say %q", err, want)
	}
	return made
}

func TestARefusalThatStandsIsNotTriedAgain(t *testing.T) {
	t.Parallel()
	if new(Tries).Again(t.Context(), errors.New("another refusal")) {
		t.Error("a refusal that stands was tried again")
	}
}

type policy struct{ err error }

func (p *policy) Error() string { return p.err.Error() }
func (p *policy) Unwrap() error { return p.err }

//go:build unix

package hostsandbox

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// dirInfo is a directory of the given owner and permissions.
type dirInfo struct {
	fs.FileInfo
	stat syscall.Stat_t
	mode fs.FileMode
}

func (d *dirInfo) Mode() fs.FileMode { return fs.ModeDir | d.mode }
func (d *dirInfo) Sys() any          { return &d.stat }

func dir(uid, gid int, mode fs.FileMode) *dirInfo {
	return &dirInfo{stat: syscall.Stat_t{Uid: uint32(uid), Gid: uint32(gid)}, mode: mode}
}

// The group and passwd entries of a Linux host and of a macOS one's files,
// whose ordinary accounts a directory service holds. "you" is user 501 in
// both.
const (
	linuxGroups   = "root:x:0:\nusers:x:100:\nyou:x:1000:\nteam:x:2000:you,them\n"
	linuxAccounts = "root:x:0:0::/root:/bin/sh\nyou:x:501:1000::/home/you:/bin/sh\n"
	macGroups     = "##\n# Group Database\n##\nwheel:*:0:root\nstaff:*:20:root\nadmin:*:80:root\n"
	macAccounts   = "##\n# User Database\n##\nroot:*:0:0:System Administrator:/var/root:/bin/sh\n"
)

// writesOn is the rule as a host that lists these entries applies it.
func writesOn(groups, accounts string) func(string, fs.FileInfo) bool {
	return func(_ string, info fs.FileInfo) bool {
		return writableBy(info, func(gid uint32) bool {
			return privateGroup(strconv.Itoa(int(gid)), "501", entries([]byte(groups)), entries([]byte(accounts)))
		})
	}
}

// TestFirstWritableAboveACwd walks chains as a host holds them: ordinary homes
// pass, and one directory another user can add to refuses, sticky or not.
func TestFirstWritableAboveACwd(t *testing.T) {
	t.Parallel()
	me := os.Getuid()
	other := me + 1
	system := dir(0, 0, 0o755)
	linux, mac := writesOn(linuxGroups, linuxAccounts), writesOn(macGroups, macAccounts)
	for name, tc := range map[string]struct {
		chain  map[string]*dirInfo
		writes func(string, fs.FileInfo) bool
		cwd    string
		want   string
	}{
		"a Linux home": {
			writes: linux, cwd: "/home/you/.cache/verdict/probe/x",
			chain: map[string]*dirInfo{"/": system, "/home": system, "/home/you": dir(me, 1000, 0o750)},
		},
		"a macOS home": {
			writes: mac, cwd: "/Users/you/Library/Caches/x",
			chain: map[string]*dirInfo{"/": system, "/Users": dir(0, 80, 0o755), "/Users/you": dir(me, 20, 0o750)},
		},
		"your private group may write": {
			writes: linux, cwd: "/home/you/.cache/x",
			chain: map[string]*dirInfo{"/": system, "/home": system, "/home/you": dir(me, 1000, 0o775)},
		},
		"staff may write": {
			writes: mac, cwd: "/Users/you/work/x", want: "/Users/you",
			chain: map[string]*dirInfo{"/": system, "/Users": system, "/Users/you": dir(me, 20, 0o775)},
		},
		"users may write": {
			writes: linux, cwd: "/home/you/work/x", want: "/home/you",
			chain: map[string]*dirInfo{"/": system, "/home": system, "/home/you": dir(me, 100, 0o775)},
		},
		"a team may write": {
			writes: linux, cwd: "/srv/team/mine/x", want: "/srv/team",
			chain: map[string]*dirInfo{"/": system, "/srv": system, "/srv/team": dir(0, 2000, 0o775)},
		},
		"a sticky shared temp": {
			writes: linux, cwd: "/tmp/snapshot/src", want: "/tmp",
			chain: map[string]*dirInfo{"/": system, "/tmp": dir(0, 0, 0o777|fs.ModeSticky)},
		},
		"another user's directory": {
			writes: linux, cwd: "/home/them/mine/x", want: "/home/them",
			chain: map[string]*dirInfo{"/": system, "/home": system, "/home/them": dir(other, 100, 0o755)},
		},
		"a world-writable root": {
			writes: linux, cwd: "/work/x", want: "/",
			chain: map[string]*dirInfo{"/": dir(0, 0, 0o777)},
		},
		"nothing to read about": {writes: linux, cwd: "/gone/x", want: "/gone", chain: map[string]*dirInfo{"/": system}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := FirstWritable(tc.cwd, statChain(tc.chain, me), tc.writes); got != tc.want {
				t.Errorf("FirstWritable(%q) = %q, want %q", tc.cwd, got, tc.want)
			}
		})
	}
}

// TestPrivateGroup holds a group to nobody but you: only then may it write
// above an unsandboxed process.
func TestPrivateGroup(t *testing.T) {
	t.Parallel()
	you := "you:x:501:1000::/home/you:/bin/sh\n"
	for name, tc := range map[string]struct {
		groups, accounts, gid string
		want                  bool
	}{
		"named after you, your primary":      {gid: "1000", groups: "you:x:1000:\n", accounts: you, want: true},
		"named after you, nobody in it":      {gid: "3000", groups: "you:x:3000:\n", accounts: you, want: true},
		"only you are listed":                {gid: "2000", groups: "build:x:2000:you\n", accounts: you, want: true},
		"another name for your account":      {gid: "1000", groups: "you:x:1000:alias\n", accounts: you + "alias:x:501:1000::/:\n", want: true},
		"named after you, someone listed":    {gid: "1000", groups: "you:x:1000:them\n", accounts: you},
		"another account's primary":          {gid: "1000", groups: "you:x:1000:\n", accounts: you + "them:x:502:1000::/:\n"},
		"a second entry lists someone":       {gid: "1000", groups: "you:x:1000:\nalso:x:1000:them\n", accounts: you},
		"staff":                              {gid: "20", groups: macGroups, accounts: macAccounts},
		"admin":                              {gid: "80", groups: macGroups, accounts: macAccounts},
		"wheel":                              {gid: "0", groups: macGroups, accounts: macAccounts},
		"users, with nobody listed":          {gid: "100", groups: linuxGroups, accounts: linuxAccounts},
		"a group the files do not hold":      {gid: "4000", groups: linuxGroups, accounts: linuxAccounts},
		"your primary, which no file lists":  {gid: "1000", groups: "root:x:0:\n", accounts: you},
		"an account the files do not hold":   {gid: "2000", groups: "build:x:2000:you\n", accounts: macAccounts},
		"empty, and named after no one here": {gid: "2000", groups: "build:x:2000:\n", accounts: you},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := privateGroup(tc.gid, "501", entries([]byte(tc.groups)), entries([]byte(tc.accounts))); got != tc.want {
				t.Errorf("privateGroup(%s) = %v, want %v", tc.gid, got, tc.want)
			}
		})
	}
}

// TestStaffWritableDirectoryIsShared asks the host about a directory macOS's
// staff group can write to.
func TestStaffWritableDirectoryIsShared(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("staff is every macOS user's primary group")
	}
	name := t.TempDir()
	if err := os.Chown(name, -1, 20); err != nil {
		t.Skipf("not a member of staff: %v", err)
	}
	for mode, want := range map[fs.FileMode]bool{0o755: false, 0o775: true} {
		if got := WritableByOthers(name, chmodded(t, name, mode)); got != want {
			t.Errorf("WritableByOthers(staff, %o) = %v, want %v", mode, got, want)
		}
	}
}

// chmodded is name's information once it has mode.
func chmodded(t *testing.T, name string, mode fs.FileMode) fs.FileInfo {
	t.Helper()
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// statChain stats the listed directories; below the last of them everything is
// your own, and nothing under /gone can be read.
func statChain(chain map[string]*dirInfo, me int) func(string) (fs.FileInfo, error) {
	return func(p string) (fs.FileInfo, error) {
		if info, ok := chain[p]; ok {
			return info, nil
		}
		if strings.HasPrefix(p, "/gone") {
			return nil, fs.ErrNotExist
		}
		return dir(me, 1000, 0o700), nil
	}
}

func madeFile(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, nil, mode); err != nil {
		t.Fatal(err)
	}
	chmodded(t, path, mode)
}

// linkedLayout is a directory of yours and one anyone can write: a program, a
// file anyone can change, and links that lead through the shared directory.
func linkedLayout(t *testing.T) (mine, shared string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mine, shared = filepath.Join(base, "mine"), filepath.Join(base, "shared")
	for _, name := range []string{mine, shared} {
		if err := os.Mkdir(name, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	madeFile(t, filepath.Join(mine, "program"), 0o700)
	madeFile(t, filepath.Join(mine, "writable"), 0o702)
	// hop is mine/program, reached through a link that sits in the shared
	// directory; dir is a directory of yours that is a link into it.
	hop := filepath.Join(shared, "hop")
	for link, target := range map[string]string{
		hop: filepath.Join(mine, "program"), filepath.Join(mine, "through"): hop, filepath.Join(mine, "dir"): shared,
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	chmodded(t, shared, 0o777|fs.ModeSticky)
	return mine, shared
}

// TestReplaceable follows a path's links: a directory anywhere on the way, or
// the file itself, that another user can write to is named.
func TestReplaceable(t *testing.T) {
	t.Parallel()
	mine, shared := linkedLayout(t)
	program, writable := filepath.Join(mine, "program"), filepath.Join(mine, "writable")
	isShared := testenv.PastSystemTemp(WritableByOthers)
	for _, tc := range []struct{ name, path, want string }{
		{name: "your own file", path: program},
		{name: "a file anyone can change", path: writable, want: writable},
		{name: "a file in a shared directory", path: filepath.Join(shared, "hop"), want: shared},
		{name: "a link that passes through one", path: filepath.Join(mine, "through"), want: shared},
		{name: "a linked directory", path: filepath.Join(mine, "dir", "hop"), want: shared},
	} {
		got, err := Replaceable(tc.path, isShared)
		if err != nil || got != tc.want {
			t.Errorf("%s: Replaceable = %q (%v), want %q", tc.name, got, err, tc.want)
		}
	}
}

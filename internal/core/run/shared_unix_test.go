//go:build unix

package run

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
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

// The account files of a Linux host and of a macOS one, whose ordinary accounts
// a directory service holds. "you" is user 501 in both.
const (
	linuxGroups   = "root:x:0:\nusers:x:100:\nyou:x:1000:\nteam:x:2000:you,them\n"
	linuxAccounts = "root:x:0:0::/root:/bin/sh\nyou:x:501:1000::/home/you:/bin/sh\n"
	macGroups     = "##\n# Group Database\n##\nwheel:*:0:root\nstaff:*:20:root\nadmin:*:80:root\n"
	macAccounts   = "##\n# User Database\n##\nroot:*:0:0:System Administrator:/var/root:/bin/sh\n"
)

// writesOn is the rule as a host with these account files applies it.
func writesOn(groups, accounts string) func(fs.FileInfo) bool {
	return func(info fs.FileInfo) bool {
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
		writes func(fs.FileInfo) bool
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
			if got := firstWritable(tc.cwd, statChain(tc.chain, me), tc.writes); got != tc.want {
				t.Errorf("firstWritable(%q) = %q, want %q", tc.cwd, got, tc.want)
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

// TestStaffWritableDirectoryIsShared asks the host's own account files about a
// directory macOS's staff group can write to.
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
		if got := writableByOthers(chmodded(t, name, mode)); got != want {
			t.Errorf("writableByOthers(staff, %o) = %v, want %v", mode, got, want)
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

// sharedAndPrivate makes a directory of your own below a shared, sticky one,
// and one with nothing shared above it.
func sharedAndPrivate(t *testing.T) (shared, below, private string) {
	t.Helper()
	base := contenttree.Resolved(t.TempDir())
	shared, private = filepath.Join(base, "shared"), filepath.Join(base, "private")
	below = filepath.Join(shared, "mine")
	for _, d := range []string{below, private} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(shared, 0o777|fs.ModeSticky); err != nil {
		t.Fatal(err)
	}
	return shared, below, private
}

// runBare runs name's stand-in as a real process under the given variables, and
// reports the directory it started in, "" when it never did.
func runBare(t *testing.T, name string, env map[string]string, optOut bool) (*core.RefusalError, string) {
	t.Helper()
	root := confinedRoot(t)
	marker := filepath.Join(t.TempDir(), "started")
	bin := plantStub(t, name, "#!/bin/sh\npwd -P > "+shellLiteral(marker)+"\nprintf '%s\\n' --cloud-fork\n")
	req := request(root, stubCommander{inner: coreexec.Watchdog{}, name: filepath.Base(bin), bin: bin})
	req.Agent = name
	req.LookPath = hostLook(bin)
	req.AllowUnsandboxedReview = optOut
	req.Environ = append(req.Environ, "HOME="+t.TempDir(), "PATH="+os.Getenv("PATH"))
	req.ProbeTimeout = fixtureProbeBudget
	maps.Copy(req.Env, env)
	_, ref := Run(t.Context(), req)
	cwd, err := os.ReadFile(marker)
	if err != nil {
		return ref, ""
	}
	return ref, strings.TrimSpace(string(cwd))
}

// TestNothingUnsandboxedStartsBelowASharedDirectory proves a probe and a launch
// outside verdict's sandbox refuse where another user can add to a directory
// above them, naming it, and start where none can.
func TestNothingUnsandboxedStartsBelowASharedDirectory(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]sharedCase{
		"the identity probe": {
			agent: "kilo", variables: []string{"XDG_CACHE_HOME"}, code: codeAgentMismatch,
			optOut: runtime.GOOS == "linux",
		},
		"the opt-out": {
			agent: "claude", variables: []string{"TMPDIR", "XDG_CACHE_HOME"}, code: "agent-spawn-failed",
			optOut: true,
		},
		"an agent's own sandbox": {
			agent: "codex", variables: []string{"TMPDIR", "XDG_CACHE_HOME"}, code: "agent-spawn-failed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.check(t)
		})
	}
}

// sharedCase is a process and the variables naming the directories it needs.
type sharedCase struct {
	agent     string
	code      string
	variables []string
	optOut    bool
}

func (tc sharedCase) check(t *testing.T) {
	t.Helper()
	shared, below, private := sharedAndPrivate(t)
	ref, cwd := runBare(t, tc.agent, named(tc.variables, below), tc.optOut)
	if ref == nil || ref.Code != tc.code || !strings.Contains(ref.Message, shared+" can be written by another user") {
		t.Errorf("refusal = %+v, want %s naming %s", ref, tc.code, shared)
	}
	if cwd != "" {
		t.Errorf("the agent started in %s, below a shared directory", cwd)
	}
	env := named(tc.variables, private)
	delete(env, "TMPDIR")
	if ref, cwd := runBare(t, tc.agent, env, tc.optOut); cwd == "" {
		t.Errorf("the agent never started in a private directory (refusal %+v)", ref)
	}
}

// named points every variable at dir.
func named(variables []string, dir string) map[string]string {
	env := map[string]string{}
	for _, variable := range variables {
		env[variable] = dir
	}
	return env
}

// TestSharedTempMovesUnsandboxedSnapshots proves a shared temp directory does
// not stop a launch outside verdict's sandbox: its copy goes under your cache
// directory.
func TestSharedTempMovesUnsandboxedSnapshots(t *testing.T) {
	t.Parallel()
	_, below, private := sharedAndPrivate(t)
	env := map[string]string{"TMPDIR": below, "XDG_CACHE_HOME": private}
	ref, cwd := runBare(t, "codex", env, false)
	if want := filepath.Join(private, "verdict", "snapshots") + string(filepath.Separator); !strings.HasPrefix(cwd, want) {
		t.Errorf("the agent started in %q, want below %s (refusal %+v)", cwd, want, ref)
	}
}

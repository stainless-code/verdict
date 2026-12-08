//go:build unix

package run

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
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

// TestFirstWritableAboveACwd walks chains as a host holds them: ordinary homes
// pass, and one directory another user can add to refuses, sticky or not.
func TestFirstWritableAboveACwd(t *testing.T) {
	t.Parallel()
	me, mine := os.Getuid(), os.Getgid()
	other, theirs := me+1, mine+1
	system := dir(0, 0, 0o755)
	for name, tc := range map[string]struct {
		chain map[string]*dirInfo
		cwd   string
		want  string
	}{
		"a Linux home": {
			cwd:   "/home/me/.cache/verdict/probe/x",
			chain: map[string]*dirInfo{"/": system, "/home": system, "/home/me": dir(me, mine, 0o750)},
		},
		"a macOS home": {
			cwd:   "/Users/me/Library/Caches/x",
			chain: map[string]*dirInfo{"/": system, "/Users": dir(0, theirs, 0o755), "/Users/me": dir(me, mine, 0o700)},
		},
		"your primary group may write": {
			cwd:   "/home/me/.cache/x",
			chain: map[string]*dirInfo{"/": system, "/home": system, "/home/me": dir(me, mine, 0o775)},
		},
		"a sticky shared temp": {
			cwd: "/tmp/snapshot/src", want: "/tmp",
			chain: map[string]*dirInfo{"/": system, "/tmp": dir(0, 0, 0o777|fs.ModeSticky)},
		},
		"another group may write": {
			cwd: "/srv/team/mine/x", want: "/srv/team",
			chain: map[string]*dirInfo{"/": system, "/srv": system, "/srv/team": dir(0, theirs, 0o775)},
		},
		"another user's directory": {
			cwd: "/home/them/mine/x", want: "/home/them",
			chain: map[string]*dirInfo{"/": system, "/home": system, "/home/them": dir(other, theirs, 0o755)},
		},
		"a world-writable root": {
			cwd: "/work/x", want: "/",
			chain: map[string]*dirInfo{"/": dir(0, 0, 0o777)},
		},
		"nothing to read about": {cwd: "/gone/x", want: "/gone", chain: map[string]*dirInfo{"/": system}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := firstWritable(tc.cwd, statChain(tc.chain, me, mine)); got != tc.want {
				t.Errorf("firstWritable(%q) = %q, want %q", tc.cwd, got, tc.want)
			}
		})
	}
}

// statChain stats the listed directories; below the last of them everything is
// your own, and nothing under /gone can be read.
func statChain(chain map[string]*dirInfo, me, mine int) func(string) (fs.FileInfo, error) {
	return func(p string) (fs.FileInfo, error) {
		if info, ok := chain[p]; ok {
			return info, nil
		}
		if strings.HasPrefix(p, "/gone") {
			return nil, fs.ErrNotExist
		}
		return dir(me, mine, 0o700), nil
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

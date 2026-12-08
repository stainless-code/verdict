//go:build unix

package run

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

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
	req.Agent, req.AllowAgentShell = name, true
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
			optOut: runtime.GOOS == "linux",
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
	ref, cwd := runBare(t, "codex", env, runtime.GOOS == "linux")
	if want := filepath.Join(private, "verdict", "snapshots") + string(filepath.Separator); !strings.HasPrefix(cwd, want) {
		t.Errorf("the agent started in %q, want below %s (refusal %+v)", cwd, want, ref)
	}
}

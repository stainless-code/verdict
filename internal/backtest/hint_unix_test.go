//go:build unix

package backtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestReplayPrintsNoHintForALaunchRefusal pins that a failed review launch is
// that candidate's row status in backtest, never the verb's refusal: no `try:`
// line, so none can send the operator to a flag or a file another verb owns.
func TestReplayPrintsNoHintForALaunchRefusal(t *testing.T) {
	for _, tc := range []struct{ code, exit string }{
		{code: "agent-failed", exit: "1"},
		{code: "no-review-artifact", exit: "0"},
	} {
		t.Run(tc.code, func(t *testing.T) { checkReplayPrintsNoHint(t, tc.code, tc.exit) })
	}
}

func checkReplayPrintsNoHint(t *testing.T, wantStatus, exit string) {
	t.Helper()
	root := replayCheckout(t, exit)
	var out, diag strings.Builder
	r := &cli.Runner{
		Cmd: "backtest", Out: &out, Human: &diag, Diag: &diag, JSONMode: true,
		Effective: cli.Defaults(), EnvNoColor: true, Now: gitDay,
	}
	env := map[string]string{"HOME": os.Getenv("HOME")}
	code := Run(t.Context(), r, []string{"replay", "--run", "hint", "--agent", "claude", "--rounds", "1"},
		readcommon.Request{Runtime: &core.Runtime{Env: env, Now: gitDay}, Root: &root, RepoRoot: root})
	if code != cli.ExitOK || !strings.Contains(out.String(), `"status": "`+wantStatus+`"`) {
		t.Fatalf("exit = %d, want a %s row\nstdout: %s\nstderr: %s", code, wantStatus, &out, &diag)
	}
	if printed := out.String() + diag.String(); strings.Contains(printed, "try:") {
		t.Errorf("backtest printed a hint:\n%s", printed)
	}
}

// TestReplayHintForAgentToolingOffersTheOptIn pins that the one refusal replay
// ends on for an agent's tooling offers what replay takes: another agent, or
// the tooling opt-in.
func TestReplayHintForAgentToolingOffersTheOptIn(t *testing.T) {
	root := replayCheckout(t, "0")
	var out, diag strings.Builder
	r := &cli.Runner{
		Cmd: "backtest", Out: &out, Human: &diag, Diag: &diag,
		Effective: cli.Defaults(), EnvNoColor: true, Now: gitDay,
	}
	env := map[string]string{"HOME": os.Getenv("HOME")}
	code := Run(t.Context(), r, []string{"replay", "--run", "hint", "--agent", "crush", "--rounds", "1"},
		readcommon.Request{Runtime: &core.Runtime{Env: env, Now: gitDay}, Root: &root, RepoRoot: root})
	printed := out.String() + diag.String()
	if code == cli.ExitOK || !strings.Contains(printed, "starts no tooling that runs code") {
		t.Fatalf("exit = %d, want the agent-tooling refusal:\n%s", code, printed)
	}
	const want = "try: pass --agent for one that needs no opt-in (the manual's Review configuration lists them), " +
		"or pass --allow-agent-tooling to accept that this one may run code from the reviewed tree\n"
	if !strings.Contains(printed, want) {
		t.Errorf("replay hint is not the one it can follow:\n%s", printed)
	}
}

// replayCheckout stands the test in a two-commit checkout whose run "hint" has
// mined the second commit, with claude and crush stubs that refuse on stderr,
// write nothing, and exit with exit.
func replayCheckout(t *testing.T, exit string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(gitCheckout(t))
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Env = root, testenv.Base(nil)
		raw, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(raw))
	}
	base := git("rev-parse", "HEAD")
	write(filepath.Join(root, "a.txt"), "two\n", 0o600)
	git("commit", "-qam", "feat: change")
	head := git("rev-parse", "HEAD")
	write(filepath.Join(root, ".verdict", "backtest", "hint", "mine.json"),
		`{"schema_version":"1","method":"szz","candidates":[{"head":"`+head+`","base":"`+base+`","pr":1}],"skipped":[]}`, 0o600)

	bin := t.TempDir()
	stub := "#!/bin/sh\necho 'stub: declined' >&2\nexit " + exit + "\n"
	write(filepath.Join(bin, "claude"), stub, 0o700)
	write(filepath.Join(bin, "crush"), stub, 0o700)
	t.Chdir(root)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	testenv.ClearAgentEnv(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	return root
}

func gitDay() time.Time { return time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC) }

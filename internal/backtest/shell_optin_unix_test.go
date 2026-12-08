//go:build unix

package backtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestReplayLaunchesAShellAgentOnlyOnTheOptIn proves replay, alone and in the
// composed form, stops on an agent whose model has a shell, and launches it
// with --allow-agent-shell.
func TestReplayLaunchesAShellAgentOnlyOnTheOptIn(t *testing.T) {
	for name, args := range map[string][]string{
		"replay":   {"replay", "--run", "hint", "--agent", "codex", "--rounds", "1"},
		"composed": {"--since", "10y", "--agent", "codex", "--rounds", "1"},
	} {
		t.Run(name, func(t *testing.T) { assertOnlyTheOptInLaunches(t, args) })
	}
}

// TestReplayLaunchesCursorOnlyOnBothOptIns proves replay takes the tooling
// opt-in too: cursor needs it and the shell one, and either alone refuses.
func TestReplayLaunchesCursorOnlyOnBothOptIns(t *testing.T) {
	for name, args := range map[string][]string{
		"replay":   {"replay", "--run", "hint", "--agent", "cursor", "--rounds", "1"},
		"composed": {"--since", "10y", "--agent", "cursor", "--rounds", "1"},
	} {
		t.Run(name, func(t *testing.T) { assertCursorNeedsBothOptIns(t, args) })
	}
}

func assertCursorNeedsBothOptIns(t *testing.T, args []string) {
	t.Helper()
	for _, tc := range []struct{ flag, refusal string }{
		{refusal: "starts no tooling that runs code"},
		{flag: "--allow-agent-shell", refusal: "starts no tooling that runs code"},
		{flag: "--allow-agent-tooling", refusal: "a review runs no command"},
	} {
		code, printed := replayWith(t, "cursor-agent", append(slices.Clone(args), strings.Fields(tc.flag)...))
		if code == cli.ExitOK || !strings.Contains(printed, tc.refusal) {
			t.Fatalf("with %q exit = %d, want %q:\n%s", tc.flag, code, tc.refusal, printed)
		}
	}
	code, printed := replayWith(t, "cursor-agent",
		append(slices.Clone(args), "--allow-agent-tooling", "--allow-agent-shell"))
	// Linux refuses cursor further on: it is not verified behind the review
	// sandbox's proxy there. Both opt-ins still have to clear their gates.
	if runtime.GOOS == "linux" {
		assertPastBothGates(t, printed)
		return
	}
	testenv.SkipRefusedSandbox(t, printed)
	if code != cli.ExitOK || strings.Contains(printed, "a review runs no command") {
		t.Fatalf("exit = %d, want the replay to launch:\n%s", code, printed)
	}
}

// assertPastBothGates holds printed to both opt-ins having been taken, and to
// nothing after them refusing for the gates they answer.
func assertPastBothGates(t *testing.T, printed string) {
	t.Helper()
	for _, gate := range []string{
		"agent-has-shell", "agent-runs-code", "a review runs no command", "starts no tooling that runs code",
	} {
		if strings.Contains(printed, gate) {
			t.Fatalf("an opt-in did not reach its gate (%s):\n%s", gate, printed)
		}
	}
	for _, want := range []string{"--allow-agent-tooling: agent 'cursor'", "--allow-agent-shell: agent 'cursor'"} {
		if !strings.Contains(printed, want) {
			t.Errorf("replay does not warn %q:\n%s", want, printed)
		}
	}
}

func assertOnlyTheOptInLaunches(t *testing.T, args []string) {
	t.Helper()
	code, printed := replayWithCodex(t, args)
	if code == cli.ExitOK || !strings.Contains(printed, "runs the commands its model writes") {
		t.Fatalf("exit = %d, want the shell refusal:\n%s", code, printed)
	}
	code, printed = replayWithCodex(t, append(args, "--allow-agent-shell"))
	testenv.SkipRefusedSandbox(t, printed)
	if code != cli.ExitOK || strings.Contains(printed, "a review runs no command") {
		t.Fatalf("exit = %d, want the replay to launch:\n%s", code, printed)
	}
}

// replayWithCodex runs one invocation in a mined checkout where codex declines.
func replayWithCodex(t *testing.T, args []string) (int, string) {
	t.Helper()
	return replayWith(t, "codex", args)
}

// replayWith is the same checkout with binary declining instead.
func replayWith(t *testing.T, binary string, args []string) (int, string) {
	t.Helper()
	root := replayCheckout(t, "1")
	commitFix(t, root)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, binary), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out, diag strings.Builder
	r := &cli.Runner{
		Cmd: "backtest", Out: &out, Human: &diag, Diag: &diag, JSONMode: true,
		Effective: cli.Defaults(), EnvNoColor: true, Now: gitDay,
	}
	env := map[string]string{"HOME": os.Getenv("HOME")}
	code := Run(t.Context(), r, args,
		readcommon.Request{Runtime: &core.Runtime{Env: env, Now: gitDay}, Root: &root, RepoRoot: root})
	return code, out.String() + diag.String()
}

// commitFix adds a numbered pull request and the fix for it, so the composed
// form mines a candidate to replay.
func commitFix(t *testing.T, root string) {
	t.Helper()
	for _, c := range [][2]string{{"feat: add the line (#7)", "three\n"}, {"fix: correct the line", "four\n"}} {
		if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte(c[1]), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "git", "commit", "-qam", c[0])
		cmd.Dir, cmd.Env = root, testenv.Base(nil)
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git commit: %v: %s", err, raw)
		}
	}
}

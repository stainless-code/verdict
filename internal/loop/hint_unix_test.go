//go:build unix

package loop

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestLoopPrintsNoHintForALaunchRefusal pins that loop reports a failed review
// launch as its stop line alone: no `try:` line, so none can send the operator
// to a flag or a file another verb owns.
func TestLoopPrintsNoHintForALaunchRefusal(t *testing.T) {
	for _, tc := range []struct{ code, exit string }{
		{code: "agent-failed", exit: "1"},
		{code: "no-review-artifact", exit: "0"},
	} {
		t.Run(tc.code, func(t *testing.T) { checkLoopPrintsNoHint(t, tc.code, tc.exit) })
	}
}

func checkLoopPrintsNoHint(t *testing.T, wantCode, exit string) {
	t.Helper()
	repo := loopCheckout(t, "echo 'stub: declined' >&2\nexit "+exit)
	r, out, diag := newRunner(false)
	req := request(t)
	req.RepoRoot = repo
	code := Run(t.Context(), r, []string{"--agent", "claude", "--output", filepath.Join(t.TempDir(), "receipts")}, req)
	if code != cli.ExitRefused || !strings.Contains(out.String(), "loop: "+wantCode+": ") {
		t.Fatalf("exit = %d, want a %s stop\nstdout: %s\nstderr: %s", code, wantCode, out, diag)
	}
	if printed := out.String() + diag.String(); strings.Contains(printed, "try:") {
		t.Errorf("loop printed a hint:\n%s", printed)
	}
}

func TestLoopPrintsTheReviewUsageLimitHint(t *testing.T) {
	repo := loopCheckout(t, "echo \"You've hit your limit · resets 4pm (UTC)\" >&2\nexit 1")
	r, out, diag := newRunner(false)
	req := request(t)
	req.RepoRoot = repo
	code := Run(t.Context(), r, []string{"--agent", "claude", "--output", filepath.Join(t.TempDir(), "receipts")}, req)
	printed := out.String() + diag.String()
	if code != cli.ExitRefused || !strings.Contains(printed, "loop: agent-failed: ") ||
		!strings.Contains(printed, "try: the agent hit its usage limit") {
		t.Fatalf("exit = %d, want the agent-failed stop and usage hint:\n%s", code, printed)
	}
	if flags := testkit.HintNames(printed); strings.Join(flags, " ") != "--agent" {
		t.Errorf("hint flags = %v, want only --agent", flags)
	}
}

// loopCheckout stands the test in a checkout with one uncommitted change, with
// a script standing in for the agent.
func loopCheckout(t *testing.T, script string) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	notes := filepath.Join(repo, "notes.txt")
	write(filepath.Join(repo, ".gitignore"), ".verdict/\n", 0o600)
	write(notes, "old\n", 0o600)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir, cmd.Env = repo, testenv.Base(nil)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "feat: base")
	write(notes, "new\n", 0o600)

	bin := t.TempDir()
	write(filepath.Join(bin, "claude"), "#!/bin/sh\n"+script+"\n", 0o700)
	t.Chdir(repo)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	testenv.ClearAgentEnv(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	return repo
}

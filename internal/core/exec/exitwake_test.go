package exec

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// shortRuns is how many short commands one timing measures, and shortRunsBound
// the time they may take together: a watchdog that notices each exit a second
// late needs at least twenty seconds, and process spawns alone need a fraction
// of the bound even on a loaded runner.
const (
	shortRuns      = 20
	shortRunsBound = 5 * time.Second
)

// hungKillBound is far under the hung child's sixty seconds, so only a kill
// returns inside it.
const hungKillBound = 20 * time.Second

// TestDeadlineDoesNotDelayAShortCommand proves a deadline costs a command
// nothing: both commanders return when the child exits, not at a later tick of
// their own.
func TestDeadlineDoesNotDelayAShortCommand(t *testing.T) {
	cmd := &core.Command{Argv: []string{"git", "--version"}, Env: testenv.Base(nil)}
	for _, tc := range []struct {
		commander core.Commander
		name      string
		budget    time.Duration
	}{
		{name: "watchdog without a deadline", commander: Watchdog{}},
		{name: "watchdog with a deadline", commander: Watchdog{}, budget: time.Minute},
		{name: "runner without a deadline", commander: Runner{}},
		{name: "runner with a deadline", commander: Runner{}, budget: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			elapsed := timeShortRuns(withBudget(t, tc.budget), t, tc.commander, cmd)
			t.Logf("%d runs of git --version: %v", shortRuns, elapsed)
			if elapsed > shortRunsBound {
				t.Errorf("%d short commands took %v, want under %v", shortRuns, elapsed, shortRunsBound)
			}
		})
	}
}

// TestHungChildIsKilledAtTheDeadline proves the deadline still ends a child
// that never exits on its own: Run returns long before the child would, no
// earlier than the budget, with the kill recorded.
func TestHungChildIsKilledAtTheDeadline(t *testing.T) {
	const budget = 500 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	start := time.Now()
	res, err := Watchdog{}.Run(ctx, &core.Command{Argv: []string{"bash", "-c", "exec sleep 60"}, Env: os.Environ()})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != sigkillExit || !res.TimedOut || res.Decoy {
		t.Errorf("result = exit %d timedOut %v decoy %v; want exit %d, timedOut true, decoy false",
			res.ExitCode, res.TimedOut, res.Decoy, sigkillExit)
	}
	if elapsed < budget || elapsed > hungKillBound {
		t.Errorf("Run took %v, want the kill between the %v budget and %v", elapsed, budget, hungKillBound)
	}
}

// TestCancelHookLeavesAnUnreapedLeaderAlone proves what the hook does when
// os/exec calls it for a leader that has exited and that Wait has not
// collected yet.
func TestCancelHookLeavesAnUnreapedLeaderAlone(t *testing.T) {
	proc, stillAnswers := startWithSurvivor(t)
	testenv.Until(t, func() bool { return unreaped(t, proc.Process.Pid) })
	assertHookLeavesAlone(t, proc)
	stillAnswers()
	wantExit(t, proc, 3)
}

// TestCancelHookLeavesAReapedLeaderAlone proves the same for a leader Wait has
// already collected, whose id is free for the kernel to reuse.
func TestCancelHookLeavesAReapedLeaderAlone(t *testing.T) {
	proc, stillAnswers := startWithSurvivor(t)
	wantExit(t, proc, 3)
	assertHookLeavesAlone(t, proc)
	stillAnswers()
}

// startWithSurvivor starts a leader that exits 3 and leaves a descendant in its
// group. The returned check asks that descendant for an answer, which only one
// that was never signaled can give.
func startWithSurvivor(t *testing.T) (*osexec.Cmd, func()) {
	t.Helper()
	dir := t.TempDir()
	ask := filepath.ToSlash(filepath.Join(dir, "ask"))
	answer := filepath.ToSlash(filepath.Join(dir, "answer"))
	proc := startLeader(t,
		`(while [ ! -e "$1" ]; do sleep 0.05; done; : > "$2") >/dev/null 2>&1 & exit 3`, ask, answer)
	t.Cleanup(func() { touch(t, ask) })
	return proc, func() {
		t.Helper()
		touch(t, ask)
		testenv.Until(t, func() bool {
			_, err := os.Stat(answer)
			return err == nil
		})
	}
}

// assertHookLeavesAlone calls the hook under an expired deadline and wants no
// timeout recorded and [os.ErrProcessDone], which keeps Wait on the leader's
// own status.
func assertHookLeavesAlone(t *testing.T, proc *osexec.Cmd) {
	t.Helper()
	expired, err := hookAtDeadline(t, proc)
	if expired || !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("hook = %v, expired %v; want os.ErrProcessDone and no timeout", err, expired)
	}
}

// startLeader starts one bash script the way the commanders start a child: the
// leader of its own tree. The script reads args as "$1" onward.
func startLeader(t *testing.T, script string, args ...string) *osexec.Cmd {
	t.Helper()
	proc := osexec.CommandContext(t.Context(), "bash", append([]string{"-c", script, "bash"}, args...)...)
	setGroup(proc, false)
	if err := startTree(proc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { releaseTree(proc) })
	return proc
}

// hookAtDeadline calls the Cancel hook under an expired deadline, reporting
// whether it recorded the timeout.
func hookAtDeadline(t *testing.T, proc *osexec.Cmd) (bool, error) {
	t.Helper()
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	var expired atomic.Bool
	err := cancelHook(ctx, proc, 0, &expired)()
	return expired.Load(), err
}

func wantExit(t *testing.T, proc *osexec.Cmd, code int) {
	t.Helper()
	err := proc.Wait()
	exitErr, ok := errors.AsType[*osexec.ExitError](err)
	if !ok || exitErr.ExitCode() != code {
		t.Fatalf("Wait = %v, want exit %d", err, code)
	}
}

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Error(err)
	}
}

// withBudget is the test's context, under a deadline when budget is set.
func withBudget(t *testing.T, budget time.Duration) context.Context {
	t.Helper()
	if budget <= 0 {
		return t.Context()
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	t.Cleanup(cancel)
	return ctx
}

func timeShortRuns(ctx context.Context, t *testing.T, commander core.Commander, cmd *core.Command) time.Duration {
	t.Helper()
	start := time.Now()
	for range shortRuns {
		res, err := commander.Run(ctx, cmd)
		if err != nil || res.ExitCode != 0 || res.TimedOut {
			t.Fatalf("result = %+v, %v, want a clean exit", res, err)
		}
	}
	return time.Since(start)
}

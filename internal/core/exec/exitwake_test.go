package exec

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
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
// that never exits on its own. TimedOut without Decoy is the watchdog's record
// that its budget stopped a running leader, so no clock is held to the budget:
// the one bound only shows Run did not wait the child out. The hook is then
// called on its own, because os/exec kills a child waitDelay after a hook that
// signals nothing, and Run's result reads the same.
func TestHungChildIsKilledAtTheDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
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
	if elapsed > hungKillBound {
		t.Errorf("Run took %v, want the kill within %v", elapsed, hungKillBound)
	}
	assertDeadlineHookEnds(t)
}

// assertDeadlineHookEnds wants the Watchdog's hook, at an expired deadline, to
// record the timeout and end a running leader itself. The leader here has no
// context that would end it otherwise.
func assertDeadlineHookEnds(t *testing.T) {
	t.Helper()
	proc := startLeader(t, "exec sleep 60")
	expired, err := hookAtDeadline(t, cancelHook, proc)
	if err != nil || !expired {
		t.Errorf("hook = %v, expired %v; want a kill recorded as the timeout", err, expired)
	}
	if _, killed := errors.AsType[*osexec.ExitError](collect(t, proc)); !killed {
		t.Error("the leader was not ended")
	}
}

// TestCancelHooksOnAnUnreapedLeader proves what each commander's hook does
// when os/exec calls it for a leader that has exited and that Wait has not
// collected yet.
func TestCancelHooksOnAnUnreapedLeader(t *testing.T) {
	switch runtime.GOOS {
	case "linux", "darwin", "windows":
	default:
		t.Skipf("leaderExited reads only a collected exit on %s", runtime.GOOS)
	}
	proc, left := startWithSurvivor(t)
	testenv.Until(t, func() bool { return unreaped(t, proc.Process.Pid) })
	assertWatchdogHookLeaves(t, proc, left)
	assertRunnerHookEnds(t, proc, left)
	wantSurvivorLeaderExit(t, proc)
}

// TestCancelHooksOnAReapedLeader proves the same for a leader Wait has already
// collected.
func TestCancelHooksOnAReapedLeader(t *testing.T) {
	proc, left := startWithSurvivor(t)
	wantSurvivorLeaderExit(t, proc)
	assertWatchdogHookLeaves(t, proc, left)
	assertRunnerHookEnds(t, proc, left)
}

// survivor is the descendant a leader left running: it writes answer once ask
// exists, which only a process nothing has signaled can do.
type survivor struct{ pidFile, ask, answer string }

// survivorLeaderExit is the status a [startWithSurvivor] leader chooses.
const survivorLeaderExit = 3

// startWithSurvivor starts a leader that exits 3 and leaves a [survivor] in its
// group.
func startWithSurvivor(t *testing.T) (*osexec.Cmd, survivor) {
	t.Helper()
	dir := t.TempDir()
	left := survivor{
		pidFile: filepath.ToSlash(filepath.Join(dir, "survivor.pid")),
		ask:     filepath.ToSlash(filepath.Join(dir, "ask")),
		answer:  filepath.ToSlash(filepath.Join(dir, "answer")),
	}
	proc := startLeader(t, `(while [ ! -e "$1" ]; do sleep 0.05; done; : > "$2"; while :; do sleep 0.05; done) `+
		`>/dev/null 2>&1 & `+pidReport(left.pidFile)+`; exit 3`, left.ask, left.answer)
	t.Cleanup(func() { _ = killGroup(proc) }) //nolint:errcheck // reaps the survivor a failed check left
	return proc, left
}

// assertWatchdogHookLeaves wants the Watchdog's hook to leave an exited
// leader's descendant running, for the orphan sweep to end and report.
func assertWatchdogHookLeaves(t *testing.T, proc *osexec.Cmd, left survivor) {
	t.Helper()
	assertExitedLeaderVerdict(t, cancelHook, proc)
	touch(t, left.ask)
	testenv.Until(t, func() bool {
		_, err := os.Stat(left.answer)
		return err == nil
	})
}

// assertRunnerHookEnds wants the Runner's hook to end that descendant.
func assertRunnerHookEnds(t *testing.T, proc *osexec.Cmd, left survivor) {
	t.Helper()
	assertExitedLeaderVerdict(t, runnerCancel, proc)
	assertPidDead(t, left.pidFile)
}

// assertExitedLeaderVerdict calls a hook under an expired deadline and wants no
// timeout recorded and [os.ErrProcessDone], which keeps Wait on the leader's
// own status.
func assertExitedLeaderVerdict(t *testing.T, hook hookMaker, proc *osexec.Cmd) {
	t.Helper()
	expired, err := hookAtDeadline(t, hook, proc)
	if expired || !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("hook = %v, expired %v; want os.ErrProcessDone and no timeout", err, expired)
	}
}

// startLeader starts one bash script the way the commanders start a child: the
// leader of its own tree. The script reads args as "$1" onward.
func startLeader(t *testing.T, script string, args ...string) *osexec.Cmd {
	t.Helper()
	proc := osexec.CommandContext(t.Context(), "bash", append([]string{"-c", script, "bash"}, args...)...)
	if err := setGroup(proc, false); err != nil {
		t.Fatal(err)
	}
	if err := startTree(proc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { releaseTree(proc) })
	return proc
}

// hookMaker is [cancelHook] or [runnerCancel].
type hookMaker func(context.Context, *osexec.Cmd, time.Duration, *atomic.Bool) func() error

// hookAtDeadline calls a Cancel hook under an expired deadline, reporting
// whether it recorded the timeout.
func hookAtDeadline(t *testing.T, hook hookMaker, proc *osexec.Cmd) (bool, error) {
	t.Helper()
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	var expired atomic.Bool
	err := hook(ctx, proc, 0, &expired)()
	return expired.Load(), err
}

// collect waits for proc under [testenv.Until]'s bound. A child that never
// exits fails the test, and its tree is then ended so the Wait returns.
func collect(t *testing.T, proc *osexec.Cmd) error {
	t.Helper()
	done := make(chan struct{})
	var err error
	go func() {
		err = proc.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		if !closed(done) {
			_ = killGroup(proc) //nolint:errcheck // the test has already failed
		}
		<-done
	})
	testenv.Until(t, func() bool { return closed(done) })
	return err
}

func closed(done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// wantSurvivorLeaderExit collects a [startWithSurvivor] leader and wants the
// status it chose.
func wantSurvivorLeaderExit(t *testing.T, proc *osexec.Cmd) {
	t.Helper()
	err := collect(t, proc)
	exitErr, ok := errors.AsType[*osexec.ExitError](err)
	if !ok || exitErr.ExitCode() != survivorLeaderExit {
		t.Fatalf("Wait = %v, want exit %d", err, survivorLeaderExit)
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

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

const (
	shortRuns      = 20
	shortRunsBound = 5 * time.Second
)

const hungKillBound = 20 * time.Second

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

func TestCancelHooksOnAReapedLeader(t *testing.T) {
	proc, left := startWithSurvivor(t)
	wantSurvivorLeaderExit(t, proc)
	assertWatchdogHookLeaves(t, proc, left)
	assertRunnerHookEnds(t, proc, left)
}

type survivor struct{ pidFile, ask, answer string }

const survivorLeaderExit = 3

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

func assertWatchdogHookLeaves(t *testing.T, proc *osexec.Cmd, left survivor) {
	t.Helper()
	assertExitedLeaderVerdict(t, cancelHook, proc)
	touch(t, left.ask)
	testenv.Until(t, func() bool {
		_, err := os.Stat(left.answer)
		return err == nil
	})
}

func assertRunnerHookEnds(t *testing.T, proc *osexec.Cmd, left survivor) {
	t.Helper()
	assertExitedLeaderVerdict(t, runnerCancel, proc)
	assertPidDead(t, left.pidFile)
}

func assertExitedLeaderVerdict(t *testing.T, hook hookMaker, proc *osexec.Cmd) {
	t.Helper()
	expired, err := hookAtDeadline(t, hook, proc)
	if expired || !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("hook = %v, expired %v; want os.ErrProcessDone and no timeout", err, expired)
	}
}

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

type hookMaker func(context.Context, *osexec.Cmd, time.Duration, *atomic.Bool) func() error

func hookAtDeadline(t *testing.T, hook hookMaker, proc *osexec.Cmd) (bool, error) {
	t.Helper()
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	var expired atomic.Bool
	err := hook(ctx, proc, 0, &expired)()
	return expired.Load(), err
}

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

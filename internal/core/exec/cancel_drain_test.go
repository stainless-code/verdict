package exec

import (
	"context"
	"errors"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestCancelEndsDescendantHoldingThePipe(t *testing.T) {
	deadline, cancel := context.DeadlineExceeded, context.Canceled
	for _, tc := range []struct {
		commander core.Commander
		cause     error
		name      string
		grace     time.Duration
		decoy     bool
	}{
		{name: "watchdog deadline", commander: Watchdog{}, cause: deadline, decoy: true},
		{name: "watchdog deadline with grace", commander: Watchdog{}, cause: deadline, grace: time.Second, decoy: true},
		{name: "watchdog cancel", commander: Watchdog{}, cause: cancel, decoy: true},
		{name: "watchdog cancel with grace", commander: Watchdog{}, cause: cancel, grace: time.Second, decoy: true},
		{name: "runner deadline", commander: Runner{}, cause: deadline},
		{name: "runner deadline with grace", commander: Runner{}, cause: deadline, grace: time.Second},
		{name: "runner cancel", commander: Runner{}, cause: cancel},
		{name: "runner cancel with grace", commander: Runner{}, cause: cancel, grace: time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drain := cancelDrain(t, tc.commander, tc.cause, tc.grace)
			assertDrain(t, &drain, tc.decoy)
		})
	}
}

func assertDrain(t *testing.T, drain *drained, decoy bool) {
	t.Helper()
	if drain.elapsed > waitDelay/2 {
		t.Errorf("Run returned %v after the context ended, want under %v", drain.elapsed, waitDelay/2)
	}
	if drain.res.TimedOut != decoy || drain.res.Decoy != decoy {
		t.Errorf("timedOut %v decoy %v, want both %v", drain.res.TimedOut, drain.res.Decoy, decoy)
	}
	assertPidDead(t, drain.holder)
}

type firedContext struct {
	done  chan struct{}
	cause error
}

func newFiredContext(cause error) *firedContext {
	return &firedContext{done: make(chan struct{}), cause: cause}
}

func (c *firedContext) fire()                       { close(c.done) }
func (c *firedContext) Done() <-chan struct{}       { return c.done }
func (c *firedContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *firedContext) Value(any) any               { return nil }

func (c *firedContext) Err() error {
	select {
	case <-c.done:
		return c.cause
	default:
		return nil
	}
}

type drained struct {
	holder  string
	res     core.Result
	elapsed time.Duration
}

func cancelDrain(t *testing.T, commander core.Commander, cause error, grace time.Duration) drained {
	t.Helper()
	dir := t.TempDir()
	holder := filepath.ToSlash(filepath.Join(dir, "holder.pid"))
	leader := filepath.ToSlash(filepath.Join(dir, "leader.pid"))
	ctx := newFiredContext(cause)
	vcmd := `exec sleep 30 & ` + pidReport(holder) + `; ` + leaderReport(leader) + `; exit 0`
	type outcome struct {
		err error
		res core.Result
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := commander.Run(ctx, &core.Command{
			Argv: []string{"bash", "-c", vcmd}, Env: os.Environ(), GracePeriod: grace,
		})
		done <- outcome{err: err, res: res}
	}()
	pid := readPid(t, leader)
	testenv.Until(t, func() bool { return overOrGone(t, pid) })
	start := time.Now()
	ctx.fire()
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatal(o.err)
		}
		return drained{holder: holder, res: o.res, elapsed: time.Since(start)}
	case <-time.After(waitDelay + 5*time.Second):
		t.Fatal("Run did not return after the context ended its drain")
		return drained{}
	}
}

func overOrGone(t *testing.T, pid int) bool {
	t.Helper()
	return !pidAlive(pid) || unreaped(t, pid)
}

func TestBudgetKillOutranksTheLeftBehindRecord(t *testing.T) {
	timedOut, decoy := sweepVerdict(nil, true, true)
	if !timedOut || decoy {
		t.Errorf("timedOut %v decoy %v, want a plain timeout", timedOut, decoy)
	}
}

func TestWatcherLeavesARunningLeaderToTheCancelHook(t *testing.T) {
	proc := osexec.CommandContext(t.Context(), "bash", "-c", "read -r go")
	if err := setGroup(proc, false); err != nil {
		t.Fatal(err)
	}
	stdin, err := proc.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := startTree(proc); err != nil {
		t.Fatal(err)
	}
	defer releaseTree(proc)
	ctx := newFiredContext(context.DeadlineExceeded)
	owner := &canceller{proc: proc}
	stop := owner.watch(ctx)
	endForWatcher(t, ctx)
	stop()
	if owner.leftKilled.Load() {
		t.Error("a running leader was recorded as a left-behind tree")
	}
	if _, err := io.WriteString(stdin, "go\n"); err != nil {
		t.Errorf("the leader is gone: %v", err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(); err != nil {
		t.Errorf("Wait = %v, want the leader's own clean exit", err)
	}
}

func TestHookEndsTheTreeOfALeaderTheWatcherSawRunning(t *testing.T) {
	skipUnlessUnreapedReads(t)
	proc, left := startWithSurvivor(t)
	testenv.Until(t, func() bool { return unreaped(t, proc.Process.Pid) })
	ctx := newFiredContext(context.Canceled)
	ctx.fire()
	var owner canceller
	hook := owner.own(proc, 0, cancelHook(ctx, proc, 0, &owner.expired))
	if err := hook(); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("hook = %v, want os.ErrProcessDone", err)
	}
	if !owner.leftKilled.Load() || owner.expired.Load() {
		t.Errorf("leftKilled %v expired %v, want only the left-behind record",
			owner.leftKilled.Load(), owner.expired.Load())
	}
	assertPidDead(t, left.pidFile)
	wantSurvivorLeaderExit(t, proc)
}

func TestWatcherLeavesATreeTheHookClaimed(t *testing.T) {
	proc, left := startWithSurvivor(t)
	wantSurvivorLeaderExit(t, proc)
	var owner canceller
	if err := owner.own(proc, 0, func() error { return nil })(); err != nil {
		t.Fatal(err)
	}
	ctx := newFiredContext(context.Canceled)
	stop := owner.watch(ctx)
	endForWatcher(t, ctx)
	stop()
	if owner.leftKilled.Load() {
		t.Error("a claimed tree was recorded as left behind")
	}
	touch(t, left.ask)
	testenv.Until(t, func() bool {
		_, err := os.Stat(left.answer)
		return err == nil
	})
}

func endForWatcher(t *testing.T, ctx *firedContext) {
	t.Helper()
	testenv.Until(t, func() bool {
		select {
		case ctx.done <- struct{}{}:
			return true
		default:
			return false
		}
	})
}

func skipUnlessUnreapedReads(t *testing.T) {
	t.Helper()
	switch runtime.GOOS {
	case "linux", "darwin", "windows":
	default:
		t.Skipf("leaderExited reads only a collected exit on %s", runtime.GOOS)
	}
}

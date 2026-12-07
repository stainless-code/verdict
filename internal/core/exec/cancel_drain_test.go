package exec

import (
	"context"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestCancelEndsDescendantHoldingThePipe proves a context that ends while
// Wait is still draining a dead leader's pipe ends the descendant holding that
// pipe at once, grace or not, for both commanders. The bound is under
// waitDelay, so only an end made at the cancel passes. The watchdog reports
// the tree it had to end as a decoy timeout, for a deadline and a cancel
// alike; the runner reports no timeout.
func TestCancelEndsDescendantHoldingThePipe(t *testing.T) {
	for _, commander := range []struct {
		commander core.Commander
		name      string
		decoy     bool
	}{
		{name: "watchdog", commander: Watchdog{}, decoy: true},
		{name: "runner", commander: Runner{}},
	} {
		for _, end := range []struct {
			cause error
			name  string
		}{
			{name: "deadline", cause: context.DeadlineExceeded},
			{name: "cancel", cause: context.Canceled},
		} {
			for _, grace := range []time.Duration{0, time.Second} {
				t.Run(commander.name+"/"+end.name+"/grace "+grace.String(), func(t *testing.T) {
					drain := cancelDrain(t, commander.commander, end.cause, grace)
					if drain.elapsed > waitDelay/2 {
						t.Errorf("Run returned %v after the context ended, want under %v", drain.elapsed, waitDelay/2)
					}
					if drain.res.TimedOut != commander.decoy || drain.res.Decoy != commander.decoy {
						t.Errorf("timedOut %v decoy %v, want both %v", drain.res.TimedOut, drain.res.Decoy, commander.decoy)
					}
					assertPidDead(t, drain.holder)
				})
			}
		}
	}
}

// firedContext ends when the test says, with the cause the test picks, so a
// deadline can land after the leader is gone without racing a timer.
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

// cancelDrain runs a leader that exits at once leaving a pipe-holding
// descendant, ends the context once the leader is gone, and reports what Run
// returned and how long it took.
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
	testenv.Until(t, func() bool { return !pidAlive(pid) })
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

// TestBudgetKillOutranksTheLeftBehindRecord proves a leader the budget hook
// killed reads as a plain timeout even when the cancel watcher also found its
// tree to end.
func TestBudgetKillOutranksTheLeftBehindRecord(t *testing.T) {
	timedOut, decoy := sweepVerdict(nil, true, true)
	if !timedOut || decoy {
		t.Errorf("timedOut %v decoy %v, want a plain timeout", timedOut, decoy)
	}
}

// TestWatcherLeavesARunningLeaderToTheCancelHook proves the watcher neither
// ends nor records a leader that is still running when the context ends: the
// leader is alive to answer afterwards, so a plain timeout is never labelled an
// orphan kill.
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
	ctx.fire()
	var leftKilled atomic.Bool
	stop := watchCancel(ctx, proc, 0, &leftKilled)
	// stop alone could win the race with the ended context, so the watcher is
	// given the time a kill takes before it is stopped.
	time.Sleep(100 * time.Millisecond)
	stop()
	if leftKilled.Load() {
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

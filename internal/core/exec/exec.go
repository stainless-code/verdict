// Package exec is core's production command runners: [Watchdog] for the
// verify proof path (combined output, process group, tree kill on the
// watchdog budget, orphan sweep) and [Runner] for every verb that needs the
// streams apart. Both report completed processes as results; spawn failures
// are errors. No service body calls exec directly; tests inject a scripted
// [core.Commander] instead.
package exec

import (
	"context"
	"errors"
	"io"
	"os"
	osexec "os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/stainless-code/verdict/internal/core"
)

// Watchdog runs commands on the host with the verify watchdog contract:
// process-group kill on timeout, orphan sweep on clean exits, and the
// shell `wait` exit code (128+signo for signaled processes). It is the only
// combined-capture runner; every other verb uses [Runner].
type Watchdog struct{}

// Run starts cmd.Argv in its own process group with combined output
// capture, returning the wait status. The context deadline is the watchdog
// budget: expiry SIGKILLs the group and records itself, so TimedOut reports
// the kill this watchdog made rather than a deadline read after the exit. A
// budget adds no latency: Run waits on the exit itself. A nil Stdin or Env
// inherits the caller's. Infra failures (spawn) come back as errors; completed
// processes — any exit code — come back as results.
func (Watchdog) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) == 0 {
		return core.Result{}, &core.StartError{Err: errEmptyArgv}
	}
	var expired atomic.Bool
	proc, out, stderr, err := spawnWatched(ctx, cmd, &expired)
	if err != nil {
		return core.Result{}, &core.StartError{Err: err}
	}
	defer releaseTree(proc)
	// Wait returns once the child has exited and its output is drained, with
	// waitDelay bounding a descendant that holds the pipe. The watcher ends
	// the tree when the context ends, independently of that drain, because
	// os/exec retires its own Cancel hook once it collects the leader: a
	// descendant holding the pipe past that point would otherwise outlive
	// the cancel until WaitDelay and the sweep caught up with it.
	waitDone := make(chan struct{})
	var leftKilled atomic.Bool
	go endOnCancel(ctx, proc, cmd.GracePeriod, &expired, &leftKilled, waitDone)
	waitErr := proc.Wait()
	close(waitDone)
	timedOut, decoy := sweepVerdict(proc, expired.Load(), leftKilled.Load())
	exit := waitExit(proc, waitErr, expired.Load())
	res := core.Result{
		Stdout:          out.String(),
		ExitCode:        exit,
		TimedOut:        timedOut,
		Decoy:           decoy,
		StdoutTruncated: out.Truncated(),
		StdoutTapped:    cmd.StdoutTap != nil,
	}
	if stderr != nil {
		res.StderrTail = stderr.String()
		if stderr.Truncated() {
			// A partial first line could make quoted text look like a diagnostic.
			res.StderrTail = TrimTailNotice(res.StderrTail, cmd.StderrTailCap)
			_, res.StderrTail, _ = strings.Cut(res.StderrTail, "\n")
		}
	}
	return res, nil
}

// sweepVerdict settles the timeout flags after Wait: a left-behind tree the
// cancel watcher already ended, or one the sweep still finds, is a decoy
// timeout rather than the budget's own kill.
func sweepVerdict(proc *osexec.Cmd, timedOut, leftKilled bool) (bool, bool) {
	if leftKilled {
		return true, true
	}
	if !timedOut && sweepOrphans(proc) {
		return true, true
	}
	return timedOut, false
}

var errEmptyArgv = watchdogError("empty argv")

func spawnWatched(ctx context.Context, cmd *core.Command,
	expired *atomic.Bool,
) (*osexec.Cmd, *boundedBuffer, *boundedBuffer, error) {
	//nolint:gosec // G204: argv is the operator's own verify command (the documented bash -c model), not external input.
	proc := osexec.CommandContext(ctx, executable(cmd), cmd.Argv[1:]...)
	proc.Args[0] = cmd.Argv[0]
	if err := setGroup(proc, cmd.NewSession); err != nil {
		return nil, nil, nil, err
	}
	proc.Cancel = cancelHook(ctx, proc, cmd.GracePeriod, expired)
	proc.WaitDelay = waitDelay
	out := newBoundedBuffer(outputCap(cmd.OutputCap, VerifyOutputCap), captureTail)
	proc.Stdout = out
	if cmd.StdoutTap != nil {
		// The tap reads stdout alone, uncapped by the tail capture: stderr
		// never reaches it.
		proc.Stdout = io.MultiWriter(out, cmd.StdoutTap)
	}
	proc.Stderr = out
	var stderr *boundedBuffer
	if cmd.StderrTailCap > 0 {
		stderr = newBoundedBuffer(cmd.StderrTailCap, captureTail)
		proc.Stderr = io.MultiWriter(out, stderr)
	}
	proc.Env = cmd.Env
	proc.Stdin = cmd.Stdin
	proc.Dir = cmd.Dir
	proc.ExtraFiles = cmd.ExtraFiles
	if err := proc.Start(); err != nil {
		releaseTree(proc)
		return nil, nil, nil, watchdogError("start command: " + err.Error())
	}
	if err := armStarted(proc); err != nil {
		releaseTree(proc)
		return nil, nil, nil, err
	}
	return proc, out, stderr, nil
}

// cancelHook is the Cancel hook both commanders install: it ends the command's
// process group when the context ends while the leader is running. os/exec can
// also call it for a leader that has exited, reaped or not, because Wait
// collects the child before it retires the context watcher. This budget did not
// stop that leader, so the hook records nothing, signals nothing and returns
// [os.ErrProcessDone]. What the leader left behind is the caller's: the
// [Watchdog]'s orphan sweep ends and reports it, which a signal from here would
// hide, and [runnerCancel] ends it for the [Runner].
//
// For a running leader a deadline is the budget kill and records itself before
// the stop signal, so a child that catches SIGTERM and exits 0 still reads as
// timed out; an operator cancel records nothing, because it is not the watchdog
// firing. The look and the signal are two steps: a leader that exits between
// them was still running after its budget ended.
func cancelHook(ctx context.Context, proc *osexec.Cmd, grace time.Duration, expired *atomic.Bool) func() error {
	return func() error {
		overBudget := errors.Is(ctx.Err(), context.DeadlineExceeded)
		if leaderExited(proc.Process) {
			return os.ErrProcessDone
		}
		if overBudget {
			expired.Store(true)
		}
		terminateGroup(proc, grace)
		return nil
	}
}

// endOnCancel ends the tree when ctx ends, and leaves when Wait returns.
// It ends with waitDone or after the tree's grace, whichever the context
// asked for first.
func endOnCancel(ctx context.Context, proc *osexec.Cmd, grace time.Duration, expired, leftKilled *atomic.Bool, waitDone <-chan struct{}) {
	select {
	case <-ctx.Done():
		endTreeOnCancel(ctx, proc, grace, expired, leftKilled)
	case <-waitDone:
	}
}

// endTreeOnCancel ends a running leader through the budget hook, and a
// leader that already exited through the tree it left: the second look is
// what a leader that exits while the hook is blocked needs.
func endTreeOnCancel(ctx context.Context, proc *osexec.Cmd, grace time.Duration, expired, leftKilled *atomic.Bool) {
	if leaderExited(proc.Process) {
		killLeftBehind(ctx, proc, grace, leftKilled)
		return
	}
	if err := cancelHook(ctx, proc, grace, expired)(); errors.Is(err, os.ErrProcessDone) {
		killLeftBehind(ctx, proc, grace, leftKilled)
	}
}

// killLeftBehind ends what an exited leader left in its tree, recording the
// kill when a deadline made it, because that is the orphan sweep's verdict
// arrived early: an empty tree was the leader's own exit, not a survivor.
func killLeftBehind(ctx context.Context, proc *osexec.Cmd, grace time.Duration, leftKilled *atomic.Bool) {
	if !treeSignalable(proc) {
		return
	}
	terminateGroup(proc, grace)
	if leftKilled != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		leftKilled.Store(true)
	}
}

// waitExit translates one Wait result into the wait status callers record. A
// child that exited on its own keeps the status it chose: once a Cancel hook
// has run, os/exec reports the context error in place of a successful exit, and
// a graceful shutdown routinely ends that way.
func waitExit(proc *osexec.Cmd, waitErr error, timedOut bool) int {
	if exitErr, ok := errors.AsType[*osexec.ExitError](waitErr); ok {
		return waitStatusCode(exitErr, timedOut)
	}
	if waitErr == nil || errors.Is(waitErr, osexec.ErrWaitDelay) || contextDone(waitErr, proc) {
		return 0
	}
	if timedOut {
		return sigkillExit
	}
	return 1
}

// contextDone reports os/exec's substitution of the context error for a
// successful exit after Cancel ran. The status the child chose is the truth,
// not the deadline that asked it to stop.
func contextDone(err error, proc *osexec.Cmd) bool {
	if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		return false
	}
	state := proc.ProcessState
	return state != nil && state.Success()
}

func waitStatusCode(exitErr *osexec.ExitError, timedOut bool) int {
	if timedOut {
		if code, ok := timeoutExitCode(); ok {
			return code
		}
	}
	ws, ok := waitStatusOf(exitErr)
	if !ok {
		if timedOut {
			return sigkillExit
		}
		return 1
	}
	if ws.signaled {
		return sigOffset + ws.signal
	}
	return ws.status
}

const sigkillExit = 137

const sigOffset = 128

// executable is the program a command runs: its resolved Path when the
// caller pinned one, else Argv[0], resolved against PATH.
func executable(cmd *core.Command) string {
	if cmd.Path != "" {
		return cmd.Path
	}
	return cmd.Argv[0]
}

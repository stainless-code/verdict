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
// budget adds no latency: Run waits on the exit itself. A tree the leader left
// behind reads as TimedOut and Decoy whether a deadline, a cancel, or the
// orphan sweep ended it. A nil Stdin or Env inherits the caller's. Infra
// failures (spawn) come back as errors; completed processes — any exit code —
// come back as results.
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
	// waitDelay bounding a descendant that holds the pipe.
	var leftKilled atomic.Bool
	stop := watchCancel(ctx, proc, cmd.GracePeriod, &leftKilled)
	waitErr := proc.Wait()
	stop()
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

// sweepVerdict settles the timeout flags after Wait. The budget's kill of a
// running leader comes first; otherwise a tree the leader left behind, ended
// by the cancel watcher or found by the sweep, is a decoy timeout.
func sweepVerdict(proc *osexec.Cmd, timedOut, leftKilled bool) (bool, bool) {
	switch {
	case timedOut:
		return true, false
	case leftKilled || sweepOrphans(proc):
		return true, true
	}
	return false, false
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

// watchCancel ends what an exited leader left in its tree as soon as ctx ends,
// because os/exec retires its Cancel hook once it collects the leader. A leader
// still running is the hook's to end, so the watcher never claims that kill.
// stop waits for the watcher, so leftKilled is settled and the tree handle is
// free to release once it returns.
func watchCancel(ctx context.Context, proc *osexec.Cmd, grace time.Duration, leftKilled *atomic.Bool) (stop func()) {
	waitDone := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-ctx.Done():
			if leaderExited(proc.Process) {
				killLeftBehind(proc, grace, leftKilled)
			}
		case <-waitDone:
		}
	}()
	return func() {
		close(waitDone)
		<-watched
	}
}

// killLeftBehind ends the survivors of an exited leader and records that there
// were any, before the signal that can release Wait. An empty tree was the
// leader's own exit.
func killLeftBehind(proc *osexec.Cmd, grace time.Duration, leftKilled *atomic.Bool) {
	if !treeSignalable(proc) {
		return
	}
	if leftKilled != nil {
		leftKilled.Store(true)
	}
	terminateGroup(proc, grace)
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

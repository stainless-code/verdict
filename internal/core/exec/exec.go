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
	osexec "os/exec"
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
	proc, out, err := spawnWatched(ctx, cmd, &expired)
	if err != nil {
		return core.Result{}, &core.StartError{Err: err}
	}
	defer releaseTree(proc)
	// Wait returns once the child has exited and its output is drained, with
	// waitDelay bounding a descendant that holds the pipe. Nothing polls beside
	// it: os/exec calls the Cancel hook when the context ends before the child
	// is reaped, and not after, so a child that exited inside its budget is not
	// read as killed while its tree lives on; the sweep below rules on that tree.
	waitErr := proc.Wait()
	timedOut := expired.Load()
	exit := waitExit(proc, waitErr, timedOut)
	decoy := false
	if !timedOut && sweepOrphans(proc) {
		timedOut = true
		decoy = true
	}
	return core.Result{
		Stdout:          out.String(),
		ExitCode:        exit,
		TimedOut:        timedOut,
		Decoy:           decoy,
		StdoutTruncated: out.Truncated(),
		StdoutTapped:    cmd.StdoutTap != nil,
	}, nil
}

var errEmptyArgv = watchdogError("empty argv")

// WatchdogEnforced reports whether ps(1) resolves, and is always true on
// Windows. The verify service warns through its own progress observer when
// false. The Cancel hook's deadline kill does not run ps.
func WatchdogEnforced() bool {
	return havePS()
}

func spawnWatched(ctx context.Context, cmd *core.Command,
	expired *atomic.Bool,
) (*osexec.Cmd, *boundedBuffer, error) {
	//nolint:gosec // G204: argv is the operator's own verify command (the documented bash -c model), not external input.
	proc := osexec.CommandContext(ctx, executable(cmd), cmd.Argv[1:]...)
	proc.Args[0] = cmd.Argv[0]
	setGroup(proc, cmd.NewSession)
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
	proc.Env = cmd.Env
	proc.Stdin = cmd.Stdin
	proc.Dir = cmd.Dir
	proc.ExtraFiles = cmd.ExtraFiles
	if err := proc.Start(); err != nil {
		releaseTree(proc)
		return nil, nil, watchdogError("start command: " + err.Error())
	}
	if err := armStarted(proc); err != nil {
		releaseTree(proc)
		return nil, nil, err
	}
	return proc, out, nil
}

// cancelHook is the Cancel hook both commanders install: it ends the command's
// process group when the context ends. A deadline is the budget kill and
// records itself before the stop signal, so a child that catches SIGTERM and
// exits 0 still reads as timed out; an operator cancel records nothing, because
// it is not the watchdog firing.
func cancelHook(ctx context.Context, proc *osexec.Cmd, grace time.Duration, expired *atomic.Bool) func() error {
	return func() error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			expired.Store(true)
		}
		terminateGroup(proc, grace)
		return nil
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

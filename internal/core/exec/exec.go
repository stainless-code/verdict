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
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stainless-code/verdict/internal/childenv"
	"github.com/stainless-code/verdict/internal/core"
)

// Watchdog runs commands on the host with the verify watchdog contract:
// process-group kill on timeout, orphan sweep on clean exits, and the
// shell `wait` exit code (128+signo for signaled processes). It is the only
// combined-capture runner; every other verb uses [Runner].
type Watchdog struct {
	// table is the process reader a test replaces; nil is [processTable].
	table processReader
}

// Run starts cmd.Argv in its own process group with combined output
// capture — unless [core.Command.StdoutSink] asks for the streams apart —
// returning the wait status. The context deadline is the watchdog
// budget: expiry SIGKILLs the group and records itself, so TimedOut reports
// the kill this watchdog made rather than a deadline read after the exit. A
// budget adds no latency: Run waits on the exit itself. A tree the leader left
// behind reads as TimedOut and Decoy whether a deadline, a cancel, or the
// orphan sweep ended it. A nil Stdin or Env inherits the caller's. Infra
// failures (spawn) come back as errors; completed processes — any exit code —
// come back as results.
func (d Watchdog) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	read := d.table
	if read == nil {
		read = processTable
	}
	cmd, mark, err := ready(ctx, cmd, read)
	if err != nil {
		return core.Result{}, &core.StartError{Err: err}
	}
	defer mark.close()
	var owner canceller
	child, err := spawnWatched(ctx, cmd, &owner)
	if err != nil {
		return core.Result{}, &core.StartError{Err: err}
	}
	proc, out, stderr := child.proc, child.out, child.stderr
	defer releaseTree(proc)
	stop := owner.watch(ctx)
	stopMemory := watchMemory(ctx, proc, &memoryWatch{capBytes: cmd.MemoryCap, mark: mark, read: read, halt: owner.halt})
	// await returns once the child has exited and its output is drained, with
	// waitDelay bounding a descendant that holds the pipe.
	child.leader.await()
	stop()
	// The leader stays uncollected through the sweep and the last reading of
	// its tree, so its number and its group's stay its own.
	timedOut, decoy := owner.sweep()
	memory := stopMemory()
	swept, sweepErr := mark.end(context.WithoutCancel(ctx), read)
	timedOut, decoy = withEscaped(timedOut, decoy, leftRunning(&memory, swept, sweepErr, cmd.MemoryCap > 0))
	exit := waitExit(proc, owner.collect(child.leader), owner.expired.Load())
	res := core.Result{
		Stdout:          out.String(),
		ExitCode:        exit,
		TimedOut:        timedOut,
		Decoy:           decoy,
		StdoutTruncated: out.Truncated(),
		StdoutTapped:    tapped(cmd),
		Stopped:         owner.stopped.Load(),

		MemoryExceeded:   memory.exceeded,
		MemoryUnmeasured: memory.unmeasured,
	}
	if cmd.StdoutSink != nil {
		// The combined capture received stderr alone.
		res.Stdout, res.Stderr, res.StdoutStreamed = "", res.Stdout, true
		res.StderrTruncated, res.StdoutTruncated = res.StdoutTruncated, false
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

// tapped reports that the tap was fed: a sink takes the child's stdout in place
// of it.
func tapped(cmd *core.Command) bool { return cmd.StdoutTap != nil && cmd.StdoutSink == nil }

// ready refuses what cannot be run or watched, and returns cmd with its
// sandbox marked.
func ready(ctx context.Context, cmd *core.Command, read processReader) (*core.Command, *launchMark, error) {
	if len(cmd.Argv) == 0 {
		return nil, nil, errEmptyArgv
	}
	if err := measurable(ctx, cmd.MemoryCap, read); err != nil {
		return nil, nil, err
	}
	return markLaunch(cmd)
}

// measurable refuses a memory cap this host cannot enforce, before anything
// runs.
func measurable(ctx context.Context, capBytes int64, read processReader) error {
	if capBytes <= 0 {
		return nil
	}
	if _, err := readProcesses(ctx, read); err != nil {
		return watchdogError("the memory cap cannot be enforced: " + err.Error())
	}
	return nil
}

// leftRunning reports a launch that left something running outside its group,
// by the memory watch or by the sweep of a macOS sandbox. The sweep's find is
// an escape only for a capped launch, which owes its whole tree back. A launch
// that could not be swept may have left anything, and is unmeasured if capped.
func leftRunning(memory *memoryReport, swept bool, sweepErr error, capped bool) bool {
	if sweepErr != nil {
		memory.unmeasured = memory.unmeasured || capped
		return true
	}
	return memory.escaped || swept && capped
}

// withEscaped counts a process that left the group as the orphaned tree it is.
func withEscaped(timedOut, decoy, escaped bool) (bool, bool) {
	if escaped && !timedOut {
		return true, true
	}
	return timedOut, decoy
}

// sweepVerdict settles the timeout flags of an exited leader. The budget's kill
// of a running leader comes first; otherwise a tree the leader left behind,
// ended at the cancel or found by the sweep, is a decoy timeout.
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

// watched is one started watchdog command.
type watched struct {
	proc        *osexec.Cmd
	leader      *heldLeader
	out, stderr *boundedBuffer
}

func spawnWatched(ctx context.Context, cmd *core.Command, owner *canceller) (*watched, error) {
	//nolint:gosec // G204: argv is the operator's own verify command (the documented bash -c model), not external input.
	proc := osexec.CommandContext(ctx, executable(cmd), cmd.Argv[1:]...)
	proc.Args[0] = cmd.Argv[0]
	if err := setGroup(proc, cmd.NewSession); err != nil {
		return nil, err
	}
	proc.Cancel = owner.own(proc, cmd.GracePeriod, cancelHook(ctx, proc, cmd.GracePeriod, &owner.expired))
	proc.WaitDelay = waitDelay
	out, stderr := captureInto(proc, cmd)
	proc.Env = cmd.Env
	proc.Stdin = cmd.Stdin
	proc.Dir = cmd.Dir
	proc.ExtraFiles = cmd.ExtraFiles
	if err := childenv.Apply(proc); err != nil {
		releaseTree(proc)
		return nil, fmt.Errorf("start command: %w", err) //nolint:wrapcheck // the refusal's own words
	}
	leader, err := holdLeader(proc)
	if err != nil {
		releaseTree(proc)
		return nil, err
	}
	if err := proc.Start(); err != nil {
		leader.abandon()
		releaseTree(proc)
		// Wrapped: a caller tells a command line too long by its errno.
		return nil, fmt.Errorf("start command: %w", err) //nolint:wrapcheck // spawn message assembled here
	}
	leader.started()
	if err := armStarted(proc); err != nil {
		releaseTree(proc)
		return nil, err
	}
	return &watched{proc: proc, leader: leader, out: out, stderr: stderr}, nil
}

// captureInto wires proc's streams as cmd asks: the combined capture, and the
// stderr tail when cmd caps one.
func captureInto(proc *osexec.Cmd, cmd *core.Command) (out, stderr *boundedBuffer) {
	out = newBoundedBuffer(outputCap(cmd.OutputCap, VerifyOutputCap), captureTail)
	proc.Stdout = out
	if cmd.StdoutTap != nil {
		// The tap reads stdout alone, uncapped by the tail capture: stderr
		// never reaches it.
		proc.Stdout = io.MultiWriter(out, cmd.StdoutTap)
	}
	proc.Stderr = out
	if cmd.StdoutSink != nil {
		proc.Stdout = cmd.StdoutSink
	}
	if cmd.StderrTailCap > 0 {
		stderr = newBoundedBuffer(cmd.StderrTailCap, captureTail)
		proc.Stderr = io.MultiWriter(out, stderr)
	}
	return out, stderr
}

// cancelHook is the Cancel hook both commanders install: it ends the command's
// process group when the context ends while the leader is running. os/exec can
// also call it for a leader that has exited, reaped or not, because Wait
// collects the child before it retires the context watcher. This budget did not
// stop that leader, so the hook records nothing, signals nothing and returns
// [os.ErrProcessDone]. What the leader left behind is the caller's, because a
// signal from here would go unrecorded: the [canceller] ends and records it,
// and [runnerCancel] ends it for the [Runner].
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

// canceller is the one owner of what an ended context does to a command's
// tree. os/exec's Cancel hook and the watcher act through it one at a time,
// and only the first to signal claims the tree, so neither reads the other's
// kill as the leader's own exit.
type canceller struct {
	proc  *osexec.Cmd
	grace time.Duration
	mu    sync.Mutex
	// expired records the budget's kill of a running leader, and leftKilled a
	// tree an exited leader left behind that had to be ended.
	expired, leftKilled atomic.Bool
	// stopped records that a running leader was ended, for any reason.
	stopped atomic.Bool
	claimed bool
	// collected ends every group signal: it is set before the leader is
	// collected, and the number is free from then on.
	collected bool
}

// own binds proc to c and returns the Cancel hook to install: hook, then the
// end of the tree when hook finds the leader exited, because the watcher may
// have looked while that leader was still running.
func (c *canceller) own(proc *osexec.Cmd, grace time.Duration, hook func() error) func() error {
	c.proc, c.grace = proc, grace
	return func() error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.collected {
			return os.ErrProcessDone
		}
		err := hook()
		switch {
		case err == nil:
			c.claimed = true
			c.stopped.Store(true)
		case errors.Is(err, os.ErrProcessDone):
			c.killLeftBehind()
		}
		return err
	}
}

// halt ends the group of a leader that is still running, for a reason of the
// watchdog's own. An exited leader's group is the sweep's. The leader may exit
// after the look, but it cannot be collected before the signal: [collect] takes
// mu first.
func (c *canceller) halt() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.collected && !leaderExited(c.proc.Process) {
		_ = killGroup(c.proc) //nolint:errcheck // already gone is the goal
	}
}

// sweep settles the timeout flags of an exited leader, ending what it left
// behind. It claims the tree first, so a context ending meanwhile adds nothing.
func (c *canceller) sweep() (timedOut, decoy bool) {
	c.mu.Lock()
	c.claimed = true
	expired, leftKilled := c.expired.Load(), c.leftKilled.Load()
	c.mu.Unlock()
	return sweepVerdict(c.proc, expired, leftKilled)
}

// collect waits out a signal in flight, rules out any later one, and collects
// the leader. mu is not held while collecting: os/exec waits there for a Cancel
// hook that takes it.
func (c *canceller) collect(leader *heldLeader) error {
	c.mu.Lock()
	c.collected = true
	c.mu.Unlock()
	return leader.collect()
}

// watch ends what an exited leader left in its tree as soon as ctx ends,
// because os/exec retires its Cancel hook once it collects the leader. A leader
// still running is the hook's to end. stop waits for the watcher, so leftKilled
// is settled and the tree handle is free to release once it returns.
func (c *canceller) watch(ctx context.Context) (stop func()) {
	waitDone := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-ctx.Done():
			c.mu.Lock()
			defer c.mu.Unlock()
			if !c.collected && leaderExited(c.proc.Process) {
				c.killLeftBehind()
			}
		case <-waitDone:
		}
	}()
	return func() {
		close(waitDone)
		<-watched
	}
}

// killLeftBehind ends the survivors of an exited leader, unless the tree is
// already claimed, and records that there were any before the signal that can
// release Wait. An empty tree was the leader's own exit. The caller holds mu.
func (c *canceller) killLeftBehind() {
	if c.claimed || !treeSignalable(c.proc) {
		return
	}
	c.claimed = true
	c.leftKilled.Store(true)
	terminateGroup(c.proc, c.grace)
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

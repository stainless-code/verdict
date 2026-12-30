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

// Watchdog runs commands on the host with the verify watchdog contract.
type Watchdog struct {
	table processReader
}

// Run starts cmd.Argv in its own process group with combined output capture and
// returns the wait status. The context deadline is the watchdog budget. Spawn
// failures come back as errors; completed processes, any exit code, as results.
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
	child.leader.await()
	stop()
	timedOut, decoy := owner.sweep()
	memory := stopMemory()
	swept, sweepErr := mark.end(context.WithoutCancel(ctx), read)
	timedOut, decoy = withEscaped(timedOut, decoy, leftRunning(&memory, swept, sweepErr, cmd.MemoryCap > 0))
	unended := mayStillRun(proc, decoy, &memory, sweepErr)
	exit := waitExit(proc, owner.collect(child.leader), owner.expired.Load())
	res := core.Result{
		Stdout:          out.String(),
		ExitCode:        exit,
		TimedOut:        timedOut,
		Decoy:           decoy,
		Unended:         unended,
		StdoutTruncated: out.Truncated(),
		StdoutTapped:    tapped(cmd),
		Stopped:         owner.stopped.Load(),

		MemoryExceeded:   memory.exceeded,
		MemoryUnmeasured: memory.unmeasured,
	}
	if cmd.StdoutSink != nil {
		res.Stdout, res.Stderr, res.StdoutStreamed = "", res.Stdout, true
		res.StderrTruncated, res.StdoutTruncated = res.StdoutTruncated, false
	}
	if stderr != nil {
		res.StderrTail = stderr.String()
		if stderr.Truncated() {
			res.StderrTail = TrimTailNotice(res.StderrTail, cmd.StderrTailCap)
			_, res.StderrTail, _ = strings.Cut(res.StderrTail, "\n")
		}
	}
	return res, nil
}

func tapped(cmd *core.Command) bool { return cmd.StdoutTap != nil && cmd.StdoutSink == nil }

func ready(ctx context.Context, cmd *core.Command, read processReader) (*core.Command, *launchMark, error) {
	if len(cmd.Argv) == 0 {
		return nil, nil, errEmptyArgv
	}
	if err := measurable(ctx, cmd.MemoryCap, read); err != nil {
		return nil, nil, err
	}
	return markLaunch(cmd)
}

func measurable(ctx context.Context, capBytes int64, read processReader) error {
	if capBytes <= 0 {
		return nil
	}
	if _, err := readProcesses(ctx, read); err != nil {
		return watchdogError("the memory cap cannot be enforced: " + err.Error())
	}
	return nil
}

// mayStillRun reports a sweep of a decoy that cannot vouch that all is gone.
func mayStillRun(proc *osexec.Cmd, decoy bool, memory *memoryReport, sweepErr error) bool {
	return decoy && (sweepErr != nil || memory.escaped || !treeEnded(proc))
}

func leftRunning(memory *memoryReport, swept bool, sweepErr error, capped bool) bool {
	if sweepErr != nil {
		memory.unmeasured = memory.unmeasured || capped
		return true
	}
	return memory.escaped || swept && capped
}

func withEscaped(timedOut, decoy, escaped bool) (bool, bool) {
	if escaped && !timedOut {
		return true, true
	}
	return timedOut, decoy
}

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
		return nil, fmt.Errorf("start command: %w", err) //nolint:wrapcheck // spawn message assembled here
	}
	leader.started()
	if err := armStarted(proc); err != nil {
		releaseTree(proc)
		return nil, err
	}
	return &watched{proc: proc, leader: leader, out: out, stderr: stderr}, nil
}

func captureInto(proc *osexec.Cmd, cmd *core.Command) (out, stderr *boundedBuffer) {
	out = newBoundedBuffer(outputCap(cmd.OutputCap, VerifyOutputCap), captureTail)
	proc.Stdout = out
	if cmd.StdoutTap != nil {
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

type canceller struct {
	proc                *osexec.Cmd
	grace               time.Duration
	mu                  sync.Mutex
	expired, leftKilled atomic.Bool
	stopped             atomic.Bool
	claimed             bool
	collected           bool
}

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

func (c *canceller) halt() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.collected && !leaderExited(c.proc.Process) {
		_ = killGroup(c.proc) //nolint:errcheck // already gone is the goal
	}
}

func (c *canceller) sweep() (timedOut, decoy bool) {
	c.mu.Lock()
	c.claimed = true
	expired, leftKilled := c.expired.Load(), c.leftKilled.Load()
	c.mu.Unlock()
	return sweepVerdict(c.proc, expired, leftKilled)
}

func (c *canceller) collect(leader *heldLeader) error {
	c.mu.Lock()
	c.collected = true
	c.mu.Unlock()
	return leader.collect()
}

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

func (c *canceller) killLeftBehind() {
	if c.claimed || !treeSignalable(c.proc) {
		return
	}
	c.claimed = true
	c.leftKilled.Store(true)
	terminateGroup(c.proc, c.grace)
}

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

func executable(cmd *core.Command) string {
	if cmd.Path != "" {
		return cmd.Path
	}
	return cmd.Argv[0]
}

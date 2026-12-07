package exec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	osexec "os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/stainless-code/verdict/internal/core"
)

// Runner runs one process with separated stdout/stderr capture for the read,
// fetch, post, fix, init, and threads verbs: the `gh` reads
// stdout while probe stderr stages beside the bundle, so the two streams must
// not mix the way the [Watchdog]'s combined proof capture does. Stdout keeps
// its head (callers parse it as a complete document) and stderr keeps its tail
// (the real error survives), both bounded by the runner's cap.
//
// Spawn failures come back as errors; completed processes — any exit code —
// come back as results with the wait code, so callers map non-zero
// exits to their verb's warn-or-refuse posture instead of unpacking an error
// (GO-EXEC-05). An over-cap stdout returns [core.OutputCappedError]: the
// captured head cannot stand in for the whole document. A context deadline
// that kills the tree records itself in [core.Result.TimedOut], so a caller
// reads the kill instead of inferring one from the clock. A context that ends
// after the leader exited, with Run still waiting, ends what the leader left in
// its tree and records no timeout.
//
// The zero value is the read-verb posture: [ReadOutputCap], no missing-tool
// pre-check, and inherits the caller's stdin. The fetch and scaffold verbs
// pass their own cap and opt into the pre-check.
type Runner struct {
	// Stdin feeds commands that leave [core.Command.Stdin] nil. Nil (the
	// default) inherits this process's stdin, exactly like os/exec.
	Stdin io.Reader
	// OutputCap is the per-stream capture cap for commands that leave
	// [core.Command.OutputCap] unset; 0 or negative uses [ReadOutputCap].
	OutputCap int
	// MissingTool pre-checks argv[0] and returns [core.MissingToolError]
	// when it does not resolve, so the adapter prints the frozen
	// `missing: <tool>` line with no envelope. The verbs that can shell out
	// before any progress output opt in.
	MissingTool bool
}

// Run starts cmd.Argv with separated, bounded stream capture, returning the
// wait status. A completed process returns Result with a nil error whatever
// its exit code; only a spawn failure or an over-cap stdout returns an error.
func (r Runner) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if len(cmd.Argv) == 0 {
		return core.Result{}, errEmptyArgv
	}
	argv, err := r.argv(ctx, cmd)
	if err != nil {
		return core.Result{}, err
	}
	//nolint:gosec // G204: argv is the operator's own gh/git plumbing, not external input.
	proc := osexec.CommandContext(ctx, pinned(cmd, argv[0]), argv[1:]...)
	proc.Args[0] = argv[0]
	limit := r.captureCap(cmd)
	stdout := newBoundedBuffer(limit, captureHead)
	stderr := newBoundedBuffer(limit, captureTail)
	proc.Stdout = stdout
	if cmd.StdoutSink != nil {
		proc.Stdout = cmd.StdoutSink
	}
	proc.Stderr = stderr
	proc.Stdin = commandStdin(cmd, r.Stdin)
	proc.Env = cmd.Env
	proc.Dir = cmd.Dir
	proc.ExtraFiles = cmd.ExtraFiles
	proc.WaitDelay = waitDelay
	if err := setGroup(proc, cmd.NewSession); err != nil {
		return core.Result{}, err
	}
	var owner canceller
	proc.Cancel = owner.own(proc, cmd.GracePeriod, runnerCancel(ctx, proc, cmd.GracePeriod, &owner.expired))
	if err := startTree(proc); err != nil {
		return core.Result{}, err
	}
	defer releaseTree(proc)
	stop := owner.watch(ctx)
	runErr := proc.Wait()
	stop()
	endLeftBehind(ctx, proc, cmd.GracePeriod)
	res, err := waitResult(cmd, proc, runErr, stdout, stderr, limit, owner.expired.Load())
	res.Stopped = owner.stopped.Load()
	return res, err
}

// waitResult renders one collected process: its streams, its wait code, and
// the over-cap refusal a truncated stdout earns.
func waitResult(cmd *core.Command, proc *osexec.Cmd, runErr error,
	stdout, stderr *boundedBuffer, limit int, timedOut bool,
) (core.Result, error) {
	res := core.Result{
		Stdout:          stdout.String(),
		Stderr:          stderr.String(),
		TimedOut:        timedOut,
		StdoutTruncated: stdout.Truncated(),
		StderrTruncated: stderr.Truncated(),
		StdoutStreamed:  cmd.StdoutSink != nil,
	}
	if exitErr, ok := errors.AsType[*osexec.ExitError](runErr); ok {
		res.ExitCode = waitStatusCode(exitErr, false)
	} else if runErr != nil && !errors.Is(runErr, osexec.ErrWaitDelay) && !contextDone(runErr, proc) {
		return res, fmt.Errorf("%s: %w", cmd.Argv[0], runErr) //nolint:wrapcheck // locally constructed spawn message, not an external error
	}
	if res.StdoutTruncated {
		return res, &core.OutputCappedError{Stream: "stdout", Limit: limit, ReadBytes: stdout.Seen()}
	}
	return res, nil
}

// runnerCancel is the Runner's Cancel hook: [cancelHook], plus the end of what
// an already exited leader left in its group. A group id stays taken while the
// group has a member, so the signal reaches that tree alone, and an empty group
// answers ESRCH.
func runnerCancel(ctx context.Context, proc *osexec.Cmd, grace time.Duration, expired *atomic.Bool) func() error {
	cancel := cancelHook(ctx, proc, grace, expired)
	return func() error {
		err := cancel()
		if errors.Is(err, os.ErrProcessDone) {
			terminateGroup(proc, grace)
		}
		return err
	}
}

// endLeftBehind ends the tree of a collected leader when the context has ended.
// os/exec drops the Cancel hook once it collects the leader, while Wait may
// still be draining a descendant's pipe, and the Runner has no sweep to end
// that descendant later.
//
// Only a tree that still has a member is signaled. A group id cannot be reused
// while the group has members, so a group that kept one since the leader exited
// is this run's own, and can pass to another only after emptying between this
// check and the signal. The check cannot tell a group that emptied during the
// drain and had its id handed out again before the look.
func endLeftBehind(ctx context.Context, proc *osexec.Cmd, grace time.Duration) {
	if ctx.Err() != nil && treeSignalable(proc) {
		terminateGroup(proc, grace)
	}
}

// argv is the argv Run spawns: the tool must resolve when MissingTool is set,
// and every gh and glab call names the target's host itself, so GH_HOST,
// GITLAB_HOST and the CLIs' default host cannot route it elsewhere.
func (r Runner) argv(ctx context.Context, cmd *core.Command) ([]string, error) {
	if err := r.precheck(cmd.Argv[0]); err != nil {
		return nil, err
	}
	host := core.HostOf(ctx)
	getenv := func(string) string { return "" }
	if host != "" && core.ToolName(cmd.Argv[0]) == glabBin {
		getenv = envLookup(childEnviron(cmd))
	}
	argv, ref := core.PinHostArgvIn(cmd.Argv, host, getenv)
	if ref == nil && host != "" && core.ToolName(cmd.Argv[0]) == glabBin {
		ref = core.GlabEndpointConflict(host, getenv)
	}
	if ref != nil {
		return nil, ref //nolint:wrapcheck // the typed refusal reaches the verb as is, so its code renders
	}
	return argv, nil
}

// childEnviron is the environment the child is about to receive: the
// command's own Env, else the one it inherits. exec.Cmd.Environ reports it,
// so the glab endpoint check (core.GlabEndpointConflict) sees what glab will.
func childEnviron(cmd *core.Command) []string {
	return (&osexec.Cmd{Env: cmd.Env, Dir: cmd.Dir}).Environ()
}

// envLookup reads one variable out of an environment list; a later entry
// wins, as it does for the child.
func envLookup(env []string) func(string) string {
	return func(name string) string {
		value := ""
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok && sameEnvName(k, name) {
				value = v
			}
		}
		return value
	}
}

// sameEnvName compares variable names the way the OS does: Windows ignores
// case.
func sameEnvName(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// commandStdin is the command's own stdin when it sets one, else the
// runner's fallback (nil inherits this process's stdin, like os/exec).
func commandStdin(cmd *core.Command, fallback io.Reader) io.Reader {
	if cmd.Stdin != nil {
		return cmd.Stdin
	}
	return fallback
}

// startTree starts proc in its own process group and arms group termination,
// releasing the group handle on either failure: a spawn error or a Windows
// job-assignment error leaves nothing for the caller to wait on or kill.
func startTree(proc *osexec.Cmd) error {
	if err := proc.Start(); err != nil {
		releaseTree(proc)
		return fmt.Errorf("%s: %w", proc.Args[0], err) //nolint:wrapcheck // spawn message assembled here
	}
	if err := armStarted(proc); err != nil {
		releaseTree(proc)
		return err
	}
	return nil
}

func (r Runner) precheck(bin string) error {
	if !r.MissingTool {
		return nil
	}
	if _, err := osexec.LookPath(bin); err != nil {
		return &core.MissingToolError{Tool: bin}
	}
	return nil
}

func (r Runner) captureCap(cmd *core.Command) int {
	dflt := r.OutputCap
	if dflt <= 0 {
		dflt = ReadOutputCap
	}
	return outputCap(cmd.OutputCap, dflt)
}

// LookPath reports whether tool resolves, returning
// [core.MissingToolError] when it does not. Fetch calls it before its
// first spawn so the missing-tool line precedes any progress output,
// like every other tool gate.
func (Runner) LookPath(tool string) error {
	if _, err := osexec.LookPath(tool); err != nil {
		return &core.MissingToolError{Tool: tool}
	}
	return nil
}

// Gh runs ["gh", args...] through cmdr, returning the captured streams.
// ok is false when the commander is missing, the spawn fails, or gh exits
// nonzero — callers map that to their verb's warn-or-refuse posture, the
// way readcommon.Gh's error return mapped before the core move.
func Gh(ctx context.Context, cmdr core.Commander, args ...string) (stdout, stderr string, ok bool) {
	return Host(ctx, cmdr, ghBin, args...)
}

// Host runs one host CLI (gh, glab, az, cafe) with exactly the given argv and
// the same ok contract as [Gh], so a verb that preflights a non-GitHub host
// shares one call shape instead of re-deriving it.
func Host(ctx context.Context, cmdr core.Commander, bin string, args ...string) (stdout, stderr string, ok bool) {
	if cmdr == nil {
		return "", "", false
	}
	res, err := cmdr.Run(ctx, &core.Command{Argv: append([]string{bin}, args...)})
	if err != nil || res.ExitCode != 0 {
		return res.Stdout, res.Stderr, false
	}
	return res.Stdout, res.Stderr, true
}

const (
	ghBin   = "gh"
	glabBin = "glab"
)

// pinned is the program to run for argv0: the command's resolved Path when
// argv0 is still its own Argv[0], else argv0 itself.
func pinned(cmd *core.Command, argv0 string) string {
	if cmd.Path != "" && argv0 == cmd.Argv[0] {
		return cmd.Path
	}
	return argv0
}

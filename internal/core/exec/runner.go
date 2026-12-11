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

	"github.com/stainless-code/verdict/internal/childenv"
	"github.com/stainless-code/verdict/internal/core"
)

// Runner runs one process with separated stdout and stderr capture. Spawn
// failures come back as errors; completed processes, any exit code, as results.
// An over-cap stdout returns [core.OutputCappedError].
type Runner struct {
	// Stdin feeds commands that leave [core.Command.Stdin] nil.
	Stdin io.Reader
	// OutputCap is the default per-stream capture cap; 0 or negative uses [ReadOutputCap].
	OutputCap int
	// MissingTool returns [core.MissingToolError] when argv[0] does not resolve.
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
	if err := childenv.Apply(proc); err != nil {
		err = fmt.Errorf("%s: %w", argv[0], err)
		return core.Result{Stderr: err.Error()}, err //nolint:wrapcheck // spawn message assembled here
	}
	if err := setGroup(proc, cmd.NewSession); err != nil {
		return core.Result{}, err
	}
	var owner canceller
	proc.Cancel = owner.own(proc, cmd.GracePeriod, runnerCancel(ctx, proc, cmd.GracePeriod, &owner.expired))
	leader, err := holdLeader(proc)
	if err != nil {
		releaseTree(proc)
		return core.Result{}, err
	}
	if err := startTree(proc); err != nil {
		leader.abandon()
		return core.Result{}, err
	}
	leader.started()
	defer releaseTree(proc)
	stop := owner.watch(ctx)
	leader.await()
	stop()
	endLeftBehind(ctx, proc, cmd.GracePeriod)
	runErr := owner.collect(leader)
	res, err := waitResult(cmd, proc, runErr, stdout, stderr, limit, owner.expired.Load())
	res.Stopped = owner.stopped.Load()
	return res, err
}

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

func endLeftBehind(ctx context.Context, proc *osexec.Cmd, grace time.Duration) {
	if ctx.Err() != nil && treeSignalable(proc) {
		terminateGroup(proc, grace)
	}
}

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

func childEnviron(cmd *core.Command) []string {
	return (&osexec.Cmd{Env: cmd.Env, Dir: cmd.Dir}).Environ()
}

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

func sameEnvName(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func commandStdin(cmd *core.Command, fallback io.Reader) io.Reader {
	if cmd.Stdin != nil {
		return cmd.Stdin
	}
	return fallback
}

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

// LookPath returns [core.MissingToolError] when tool does not resolve.
func (Runner) LookPath(tool string) error {
	if _, err := osexec.LookPath(tool); err != nil {
		return &core.MissingToolError{Tool: tool}
	}
	return nil
}

// Gh runs ["gh", args...] through cmdr. ok is false when the commander is nil,
// the spawn fails, or gh exits nonzero.
func Gh(ctx context.Context, cmdr core.Commander, args ...string) (stdout, stderr string, ok bool) {
	return Host(ctx, cmdr, ghBin, args...)
}

// Host runs one host CLI with exactly the given argv and the same ok contract
// as [Gh].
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

func pinned(cmd *core.Command, argv0 string) string {
	if cmd.Path != "" && argv0 == cmd.Argv[0] {
		return cmd.Path
	}
	return argv0
}

package core

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// Command is one spawned process: the argv to run, the stdin to feed it,
// the environment it inherits, and the per-stream capture cap. A nil Stdin
// inherits the caller's stdin (the verify contract); a nil Env inherits the
// process environment. ExtraFiles are inherited as descriptors 3, 4, … in
// order (POSIX only), the way a caller hands a pinned directory to a child.
type Command struct {
	Stdin io.Reader
	// Path, when set, is the executable to run in place of resolving
	// Argv[0] against PATH again; Argv[0] stays the name the child sees.
	Path      string
	StdoutTap io.Writer
	// StdoutSink, when set, asks for the streams apart: the child's stdout
	// streams to the sink and nowhere else, so [Result.Stdout] stays empty
	// whatever its size, and [Result.Stderr] holds stderr alone. A commander
	// that honors it sets [Result.StdoutStreamed]; a caller handed a Result
	// without it reads Stdout as usual.
	StdoutSink io.Writer
	Dir        string
	Argv       []string
	Env        []string
	ExtraFiles []*os.File
	OutputCap  int
	// StderrTailCap asks the watchdog to retain this many bytes of stderr
	// independently of the combined log. Zero keeps only the combined log.
	StderrTailCap int
	GracePeriod   time.Duration
	// NewSession starts the child in a session of its own, with no
	// controlling terminal, instead of only a process group of its own: it
	// cannot open the operator's /dev/tty to push input into it (TIOCSTI).
	// The group kill reaches it alike, the session leader leading its group.
	NewSession bool
	// MemoryCap, when positive, bounds the resident memory of the child and
	// every process descended from it, in bytes. The watchdog samples the tree
	// and kills it past the cap, and refuses to start where it cannot sample.
	MemoryCap int64
}

// Result is one completed process: the captured streams plus the wait
// status. ExitCode follows the wait convention (128+signo for signaled
// processes). TimedOut reports the watchdog: the budget fired or the
// post-exit sweep found an orphaned tree, so the proof is refused even
// when the exit reads 0. Decoy refines it: the parent finished while its
// tree outlived it (the orphan sweep fired, not the budget), so the
// service records the decoy marker instead of the timeout line.
// StdoutTruncated and StderrTruncated report a capture that hit its cap;
// the returned stream carries a truncation notice in place of the dropped
// bytes.
type Result struct {
	Stdout          string
	Stderr          string
	StderrTail      string
	ExitCode        int
	TimedOut        bool
	Decoy           bool
	StdoutTruncated bool
	StderrTruncated bool
	// StdoutTapped reports that the commander fed Command.StdoutTap.
	StdoutTapped bool
	// StdoutStreamed reports that the commander fed Command.StdoutSink.
	StdoutStreamed bool
	// Stopped reports that the context ended while the command was still
	// running and the commander stopped it, on a deadline or a cancel alike. A
	// command that exited on its own reads false, however late.
	Stopped bool
	// MemoryExceeded reports that the tree passed [Command.MemoryCap], and
	// MemoryUnmeasured that it could no longer be sampled; either way the
	// commander killed it.
	MemoryExceeded   bool
	MemoryUnmeasured bool
}

// Commander runs one process to completion. The production implementation
// lives in internal/core/exec and owns the process-group watchdog; tests
// inject a scripted commander. No service body calls exec directly.
type Commander interface {
	Run(ctx context.Context, cmd *Command) (Result, error)
}

// Simulation is implemented by a test double whose Run starts no host
// process, answering true. Every other commander — the production runners
// and any wrapper around them — is taken to start real host processes, so a
// review launch through it is wrapped in the host's OS sandbox: a commander
// that forgets to say otherwise fails closed, never silently bare. A wrapper
// forwards its inner commander's answer.
type Simulation interface {
	SimulatesProcesses() bool
}

// StartsHostProcesses reports whether c runs real host processes: true for
// every commander but a test double that says it simulates them.
func StartsHostProcesses(c Commander) bool {
	if c == nil {
		return false
	}
	sim, ok := c.(Simulation)
	return !ok || !sim.SimulatesProcesses()
}

// ExitFailure renders the completed process as the error its wait code
// implies — `<bin>: exit status N` — for the callers whose retry loop or
// refusal text carries a command failure. A zero wait code reads nil. The
// commander seam reports completed processes as results (GO-EXEC-05); this
// is the caller's mapping, not the commander's posture, and it exists so the
// shell-visible text has one definition.
func (r Result) ExitFailure(bin string) error {
	if r.ExitCode == 0 {
		return nil
	}
	return fmt.Errorf("%s: exit status %d", bin, r.ExitCode) //nolint:wrapcheck // locally constructed message, not an external error
}

// MissingToolError marks a missing-tool exit: the adapter prints the
// `missing: <tool>` line and exits 1 with no envelope, never a typed
// refusal. Commanders return it when argv[0] does not resolve (production
// maps the exec look-path failure; scripted commanders return it directly),
// and services pass it through untouched.
type MissingToolError struct {
	Tool string
}

// Error implements error.
func (e *MissingToolError) Error() string { return "missing tool: " + e.Tool }

// StartError is a launch that failed before its process existed: the
// binary could not be started at all. It is the one commander failure that
// proves nothing ran — every other error comes from a process that may have
// run, and spent, before it failed.
type StartError struct {
	Err error
}

// Error implements error.
func (e *StartError) Error() string { return e.Err.Error() }

// Unwrap exposes the start failure.
func (e *StartError) Unwrap() error { return e.Err }

// JobObjectError is a launch refused on Windows because the job object its
// process tree is ended through could not be set up. Errno is the Win32 error.
type JobObjectError struct {
	Step  string
	Errno syscall.Errno
}

// Error implements error.
func (e *JobObjectError) Error() string {
	return fmt.Sprintf("%s: Win32 error %d (%v)", e.Step, uint32(e.Errno), e.Errno) //nolint:gosec // G115: Win32 error codes are DWORDs
}

// OutputCappedError reports a stream that hit its capture cap before the
// child finished. A commander returns it when the capped stream is still
// expected to be a complete document (stdout that callers parse); the
// captured prefix/suffix is still attached to the result, but it is not a
// substitute for the whole stream.
type OutputCappedError struct {
	// Stream names the capped stream ("stdout" or "stderr").
	Stream string
	// Limit is the cap in bytes.
	Limit int
	// ReadBytes is how many bytes the stream delivered once the cap stopped
	// the capture, named so a refusal can say how far over the cap the child
	// ran. Zero means unmeasured: a scripted commander counts nothing.
	ReadBytes int
}

// Error implements error.
func (e *OutputCappedError) Error() string {
	if e.ReadBytes > 0 {
		return fmt.Sprintf("%s exceeded the %d-byte output cap after %d bytes", e.Stream, e.Limit, e.ReadBytes)
	}
	return fmt.Sprintf("%s exceeded the %d-byte output cap", e.Stream, e.Limit)
}

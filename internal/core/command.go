package core

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// Command is one spawned process. A nil Stdin inherits the caller's stdin; a
// nil Env inherits the process environment. ExtraFiles are inherited as
// descriptors 3, 4, … in order (POSIX only).
type Command struct {
	Stdin io.Reader
	// Path, when set, is the executable to run in place of resolving Argv[0].
	Path      string
	StdoutTap io.Writer
	// StdoutSink, when set, receives the child's stdout instead of
	// [Result.Stdout]; a commander that honors it sets [Result.StdoutStreamed].
	StdoutSink    io.Writer
	Dir           string
	Argv          []string
	Env           []string
	ExtraFiles    []*os.File
	OutputCap     int
	StderrTailCap int
	GracePeriod   time.Duration
	// NewSession starts the child in a session of its own with no controlling
	// terminal, so it cannot open the operator's /dev/tty to push input into
	// it (TIOCSTI).
	NewSession bool
	// MemoryCap, when positive, bounds the resident memory of the child tree
	// in bytes.
	MemoryCap int64
}

// Result is one completed process: the captured streams plus the wait
// status. ExitCode follows the wait convention (128+signo for signaled
// processes).
type Result struct {
	Stdout     string
	Stderr     string
	StderrTail string
	// StderrTailCut is true when StderrTail begins in the middle of what the
	// process wrote, which can be in the middle of a line, and of a secret.
	StderrTailCut bool
	ExitCode      int
	// TimedOut is true past the budget, and with Decoy.
	TimedOut bool
	// Decoy marks a command that exited by itself, with ExitCode its own, and
	// left processes running behind it. They were ended.
	Decoy bool
	// Unended marks a Decoy whose processes may still run.
	Unended          bool
	StdoutTruncated  bool
	StderrTruncated  bool
	StdoutTapped     bool
	StdoutStreamed   bool
	Stopped          bool
	MemoryExceeded   bool
	MemoryUnmeasured bool
}

// OwnOutput is what a process that failed and ended by itself printed, empty
// for one that was stopped, or left others running.
func (r Result) OwnOutput() string {
	if r.ExitCode == 0 || r.TimedOut || r.Stopped || r.MemoryExceeded {
		return ""
	}
	return r.Stdout + r.Stderr + r.StderrTail
}

// Commander runs one process to completion.
type Commander interface {
	Run(ctx context.Context, cmd *Command) (Result, error)
}

// Simulation is implemented by a test double whose Run starts no host
// process, answering true.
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
// implies, `<bin>: exit status N`; a zero wait code reads nil.
func (r Result) ExitFailure(bin string) error {
	if r.ExitCode == 0 {
		return nil
	}
	return fmt.Errorf("%s: exit status %d", bin, r.ExitCode) //nolint:wrapcheck // locally constructed message, not an external error
}

// MissingToolError marks a missing-tool exit; commanders return it when
// argv[0] does not resolve.
type MissingToolError struct {
	Tool string
}

// Error implements error.
func (e *MissingToolError) Error() string { return "missing tool: " + e.Tool }

// StartError is a launch that failed before its process existed.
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
// child finished.
type OutputCappedError struct {
	Stream    string
	Limit     int
	ReadBytes int
}

// Error implements error.
func (e *OutputCappedError) Error() string {
	if e.ReadBytes > 0 {
		return fmt.Sprintf("%s exceeded the %d-byte output cap after %d bytes", e.Stream, e.Limit, e.ReadBytes)
	}
	return fmt.Sprintf("%s exceeded the %d-byte output cap", e.Stream, e.Limit)
}

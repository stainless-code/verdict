package exec

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/storepath"
)

// macOS has no process namespace: a process that starts a session of its own
// and loses its parent is in no group, session or tree of its launch. A
// sandbox-exec launch is therefore marked, with two empty files and two rules
// at the end of its profile, one allowing the first and one denying the
// second. Every child inherits the profile and can neither drop nor change it,
// and no other profile tells the two files apart.
type launchMark struct {
	// check is the kernel's answer for one process and path ([sandboxCheck]); a
	// test replaces it.
	check                func(pid int, path string) uintptr
	dir, allowed, denied string
}

const (
	markPrefix = "verdict-mark-"
	markPerm   = 0o600

	// sandboxFilterPath and sandboxNoReport are sandbox_check's filter type
	// for a path and its flag that logs no violation.
	sandboxFilterPath = 1
	sandboxNoReport   = 1 << 30
	sandboxAllowed    = 0
	sandboxDenied     = 1

	// profileAt is where `sandbox-exec -p` takes its profile.
	profileAt = 2

	// sweepPasses bounds the rounds that stop what a launch left running.
	sweepPasses = 20
)

// libSystemCall is the runtime's own call into libSystem.
//
//go:linkname libSystemCall syscall.syscall6
func libSystemCall(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, errno syscall.Errno)

//go:cgo_import_dynamic libc_sandbox_check sandbox_check "/usr/lib/libSystem.B.dylib"

// sandboxCheckAddr is the trampoline in mark_darwin_$GOARCH.s.
var sandboxCheckAddr uintptr

// markLaunch returns cmd with its sandbox-exec profile marked, and the mark.
// Any other command is returned as it is, with no mark.
func markLaunch(cmd *core.Command) (*core.Command, *launchMark, error) {
	if len(cmd.Argv) <= profileAt || cmd.Argv[0] != hostsandbox.SandboxExecPath || cmd.Argv[1] != "-p" {
		return cmd, nil, nil
	}
	m, err := newMark()
	if err != nil {
		return nil, nil, err
	}
	rules, err := m.rules()
	if err != nil {
		m.close()
		return nil, nil, err
	}
	marked := *cmd
	marked.Argv = slices.Clone(cmd.Argv)
	marked.Argv[profileAt] += rules
	return &marked, m, nil
}

func newMark() (*launchMark, error) {
	made, err := storepath.MkdirTemp("", markPrefix)
	if err != nil {
		return nil, markError(err)
	}
	m := &launchMark{dir: made}
	// The sandbox matches the physical path.
	if m.dir, err = filepath.EvalSymlinks(made); err != nil {
		m.dir = made
		m.close()
		return nil, markError(err)
	}
	m.allowed, m.denied = filepath.Join(m.dir, "allowed"), filepath.Join(m.dir, "denied")
	for _, file := range []string{m.allowed, m.denied} {
		if err := os.WriteFile(file, nil, markPerm); err != nil {
			m.close()
			return nil, markError(err)
		}
	}
	return m, nil
}

// rules are the profile's last: no earlier rule overrides them, and the
// launch can neither change the two files nor move a directory above them.
func (m *launchMark) rules() (string, error) {
	allowed, err := markLiteral(m.allowed)
	if err != nil {
		return "", err
	}
	denied, err := markLiteral(m.denied)
	if err != nil {
		return "", err
	}
	dir, err := markLiteral(m.dir)
	if err != nil {
		return "", err
	}
	var rules strings.Builder
	rules.WriteString("(allow file-read* (literal " + allowed + "))(deny file-read* (literal " + denied + "))" +
		"(deny file-write* (subpath " + dir + "))")
	for above := filepath.Dir(m.dir); above != filepath.Dir(above); above = filepath.Dir(above) {
		quoted, err := markLiteral(above)
		if err != nil {
			return "", err
		}
		rules.WriteString("(deny file-write-unlink (literal " + quoted + "))")
	}
	return rules.String(), nil
}

func markError(err error) error { return watchdogError("mark the sandbox: " + err.Error()) }

func markLiteral(path string) (string, error) {
	quoted, err := hostsandbox.SeatbeltLiteral(path)
	if err != nil {
		return "", markError(err)
	}
	return quoted, nil
}

// holds reports whether the process pid runs under this launch's profile.
//
// The two answers are two calls, and a process can be given a profile between
// them: another launch's sandbox-exec, forked from the same parent, reads as
// unrestricted and then as denied everywhere under the temp directory, which
// is "allowed, then denied" — this profile's own pair. A profile is only ever
// added to a process, never taken away, so the denial is asked first: a change
// between the two calls can then only turn an allowance into a denial, which
// the second call refuses, and never a denial into the allowance it needs.
func (m *launchMark) holds(pid int) bool {
	return m != nil && m.answer(pid, m.denied) == sandboxDenied && m.answer(pid, m.allowed) == sandboxAllowed
}

func (m *launchMark) answer(pid int, path string) uintptr {
	if m.check != nil {
		return m.check(pid, path)
	}
	return sandboxCheck(pid, path)
}

// sandboxCheck asks the kernel whether pid may read path: [sandboxAllowed],
// [sandboxDenied], or neither when it cannot say.
func sandboxCheck(pid int, path string) uintptr {
	operation, err := syscall.BytePtrFromString("file-read-data")
	if err != nil {
		return math.MaxUint32
	}
	target, err := syscall.BytePtrFromString(path)
	if err != nil {
		return math.MaxUint32
	}
	result, _, errno := libSystemCall(sandboxCheckAddr, uintptr(pid), uintptr(unsafe.Pointer(operation)),
		sandboxFilterPath|sandboxNoReport, uintptr(unsafe.Pointer(target)), 0, 0)
	runtime.KeepAlive(operation)
	runtime.KeepAlive(target)
	if errno != 0 {
		return math.MaxUint32
	}
	// The call returns a C int: the upper half of the register is not part of it.
	return result & math.MaxUint32
}

// end stops and then kills every process of the launch still running, and
// reports whether there was one. Stopping first keeps one from forking ahead
// of the sweep. An error means some may be running yet.
func (m *launchMark) end(ctx context.Context, read processReader) (bool, error) {
	if m == nil {
		return false, nil
	}
	stopped := map[int]bool{}
	defer m.kill(stopped)
	failures := 0
	for range sweepPasses {
		found, err := m.stop(ctx, read, stopped)
		switch {
		case err != nil:
			if failures++; failures >= memoryFailures {
				return len(stopped) > 0, err
			}
		case !found:
			return len(stopped) > 0, nil
		}
	}
	return true, watchdogError("the sandbox kept starting processes while they were being ended")
}

// kill ends the stopped processes.
func (m *launchMark) kill(stopped map[int]bool) {
	for pid := range stopped {
		signalIf(pid, syscall.SIGKILL, func() bool { return m.holds(pid) })
	}
}

// stop stops the processes of the launch not yet in stopped, and reports
// whether it found one.
func (m *launchMark) stop(ctx context.Context, read processReader, stopped map[int]bool) (bool, error) {
	rows, err := readProcesses(ctx, read)
	if err != nil {
		return false, err
	}
	found := false
	for _, row := range rows {
		if stopped[row.pid] || !signalIf(row.pid, syscall.SIGSTOP, func() bool { return m.holds(row.pid) }) {
			continue
		}
		stopped[row.pid], found = true, true
	}
	return found, nil
}

// learn has nothing to add on macOS: the profile is the whole mark.
func (*launchMark) learn(int, string) bool { return false }

func (m *launchMark) close() {
	if m != nil {
		_ = storepath.RemoveAll(m.dir) // a leftover holds two empty files
	}
}

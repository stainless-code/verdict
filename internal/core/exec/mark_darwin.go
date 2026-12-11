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

type launchMark struct {
	check                func(pid int, path string) uintptr
	dir, allowed, denied string
}

const (
	markPrefix = "verdict-mark-"
	markPerm   = 0o600

	sandboxFilterPath = 1
	sandboxNoReport   = 1 << 30
	sandboxAllowed    = 0
	sandboxDenied     = 1

	profileAt = 2

	sweepPasses = 20
)

//go:linkname libSystemCall syscall.syscall6
func libSystemCall(fn, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, errno syscall.Errno)

//go:cgo_import_dynamic libc_sandbox_check sandbox_check "/usr/lib/libSystem.B.dylib"

var sandboxCheckAddr uintptr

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

func (m *launchMark) holds(pid int) bool {
	return m != nil && m.answer(pid, m.denied) == sandboxDenied && m.answer(pid, m.allowed) == sandboxAllowed
}

func (m *launchMark) answer(pid int, path string) uintptr {
	if m.check != nil {
		return m.check(pid, path)
	}
	return sandboxCheck(pid, path)
}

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

func (m *launchMark) kill(stopped map[int]bool) {
	for pid := range stopped {
		signalIf(pid, syscall.SIGKILL, func() bool { return m.holds(pid) })
	}
}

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

func (*launchMark) learn(int, string) bool { return false }

func (m *launchMark) close() {
	if m != nil {
		_ = storepath.RemoveAll(m.dir)
	}
}

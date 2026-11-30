//go:build linux || darwin

package exec

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

const (
	// idPID is waitid's P_PID: the id argument names one process.
	idPID = 1
	// cldExited through cldDumped are the si_code values of a process that is
	// over: it exited, was killed, or dumped core.
	cldExited = 1
	cldDumped = 3
)

// siginfo is the siginfo_t waitid fills, 128 bytes so it covers the struct of
// either kernel. Only si_code is read, which Linux and macOS both keep in the
// third word on the shipped architectures.
type siginfo struct {
	_    [2]int32
	code int32
	_    [29]int32
}

// leaderExited reports whether the command's leader has exited, reaped or not.
// WNOWAIT reads the state and collects nothing, so the status stays for
// os/exec's Wait. A stopped leader has not exited: macOS reports one although
// only exits were asked for (https://go.dev/issue/19314), so si_code decides. A
// state that cannot be read leaves the leader counted as running.
func leaderExited(p *os.Process) bool {
	if errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) {
		return true
	}
	var info siginfo
	_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, idPID, uintptr(p.Pid),
		uintptr(unsafe.Pointer(&info)), syscall.WEXITED|syscall.WNOHANG|syscall.WNOWAIT, 0, 0)
	if errno != 0 {
		return errno == syscall.ECHILD
	}
	return info.code >= cldExited && info.code <= cldDumped
}

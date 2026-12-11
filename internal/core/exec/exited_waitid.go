//go:build linux || darwin

package exec

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

const (
	idPID     = 1
	cldExited = 1
	cldDumped = 3
)

// siginfo is 128 bytes to cover either kernel's siginfo_t; Linux and macOS both
// keep si_code in the third word.
type siginfo struct {
	_    [2]int32
	code int32
	_    [29]int32
}

// macOS reports a stopped leader although only exits were asked for
// (https://go.dev/issue/19314), so si_code decides.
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

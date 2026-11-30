//go:build freebsd || netbsd || openbsd || dragonfly

package exec

import (
	"errors"
	"os"
	"syscall"
)

// leaderExited reports whether the command's leader has been reaped. No release
// ships for these systems, and an unreaped exit reads as running here.
func leaderExited(p *os.Process) bool {
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone)
}

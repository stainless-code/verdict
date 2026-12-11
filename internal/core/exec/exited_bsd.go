//go:build freebsd || netbsd || openbsd || dragonfly

package exec

import (
	"errors"
	"os"
	osexec "os/exec"
	"syscall"
	"time"
)

func leaderExited(p *os.Process) bool {
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone)
}

func membersLeft(leader *os.Process) bool {
	return !errors.Is(syscall.Kill(-leader.Pid, 0), syscall.ESRCH)
}

func treeSignalable(cmd *osexec.Cmd) bool {
	if cmd.Process == nil {
		return false
	}
	awaitReap(cmd.Process)
	return syscall.Kill(-cmd.Process.Pid, 0) == nil
}

func awaitReap(p *os.Process) {
	for deadline := time.Now().Add(reapPatience); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if leaderExited(p) {
			return
		}
	}
}

const reapPatience = 500 * time.Millisecond

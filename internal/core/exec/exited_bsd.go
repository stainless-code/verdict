//go:build freebsd || netbsd || openbsd || dragonfly

package exec

import (
	"errors"
	"os"
	osexec "os/exec"
	"syscall"
	"time"
)

// leaderExited reports whether the command's leader has been reaped. No release
// ships for these systems, and an unreaped exit reads as running here.
func leaderExited(p *os.Process) bool {
	return errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone)
}

// membersLeft reports whether the leader's group still has a member, which only
// ESRCH denies.
func membersLeft(leader *os.Process) bool {
	return !errors.Is(syscall.Kill(-leader.Pid, 0), syscall.ESRCH)
}

// treeSignalable reports whether the process group of an exited leader still
// has a member a signal would reach.
func treeSignalable(cmd *osexec.Cmd) bool {
	if cmd.Process == nil {
		return false
	}
	awaitReap(cmd.Process)
	return syscall.Kill(-cmd.Process.Pid, 0) == nil
}

// awaitReap waits for Wait to collect an exited leader, which until then
// answers for its group and would read as its own survivor.
func awaitReap(p *os.Process) {
	for deadline := time.Now().Add(reapPatience); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if leaderExited(p) {
			return
		}
	}
}

// reapPatience bounds [awaitReap] when nothing is waiting on the leader.
const reapPatience = 500 * time.Millisecond

//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package exec

import (
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"strings"
	"syscall"
	"time"
)

// setGroup starts the child as the leader of a process group of its own, or,
// with session, of a session of its own (and so of its group, the group id
// its pid either way): the group kill and sweep reach it the same way, and a
// new session has no controlling terminal.
func setGroup(cmd *osexec.Cmd, session bool) error {
	if session {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return nil
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

func armStarted(_ *osexec.Cmd) error { return nil }

func killGroup(cmd *osexec.Cmd) error {
	if cmd.Process == nil {
		return errNoProcess
	}
	//nolint:wrapcheck,errorlint // %v seals the boundary by design (GO-ERRORS-03)
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		return fmt.Errorf("kill verify group: %v", err)
	}
	return nil
}

// terminatePoll is the gap between two liveness reads while a grace period
// runs out.
const terminatePoll = 25 * time.Millisecond

// terminateGroup ends one process group. A zero grace keeps the posture every
// verb but the agent launcher has: SIGKILL the group at once. A positive grace
// asks the whole group to stop with SIGTERM — the group, because signaling one
// pid would leave the agent's own children running — and escalates to SIGKILL
// only when the group is still there at the end of it. ESRCH ends the wait
// immediately, so a child that honors the stop signal costs no grace at all. A
// group that emptied inside its grace is signaled no further: with its leader
// reaped, the kernel may hand the id out again.
func terminateGroup(cmd *osexec.Cmd, grace time.Duration) {
	if cmd.Process == nil {
		return
	}
	if grace > 0 && signalStop(cmd) && !groupOutlived(cmd.Process.Pid, grace) {
		return
	}
	_ = killGroup(cmd) //nolint:errcheck // no process left to report a kill failure to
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
		if errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) {
			return
		}
	}
}

// reapPatience bounds [awaitReap] when nothing is waiting on the leader.
const reapPatience = 500 * time.Millisecond

// signalStop asks the whole group to stop, reporting whether the signal was
// delivered: a group that is already gone needs no escalation either.
func signalStop(cmd *osexec.Cmd) bool {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) == nil
}

// groupOutlived reports whether the process group still has a member when the
// grace period runs out, which only ESRCH denies. The poll is a plain sleep,
// not a context wait: the escalation and the orphan sweep must happen whether
// or not a caller is still listening.
func groupOutlived(pid int, grace time.Duration) bool {
	deadline := time.Now().Add(grace)
	for {
		if errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true
		}
		time.Sleep(min(remaining, terminatePoll))
	}
}

// sweepOrphans ends what still runs in a collected leader's group once
// sweepGrace is over. The group id stays taken while the group has a member, so
// the signal reaches that tree alone. The grace is polled, so a group that
// empties, whose id the kernel may then hand out again, is dropped at the next
// look instead of signaled at the end.
func sweepOrphans(cmd *osexec.Cmd) bool {
	if cmd.Process == nil || !groupOutlived(cmd.Process.Pid, sweepGrace) {
		return false
	}
	_ = killGroup(cmd) //nolint:errcheck // a survivor the kill cannot reach is still reported
	return true
}

func waitStatusOf(exitErr *osexec.ExitError) (waitStatus, bool) {
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok {
		return waitStatus{}, false
	}
	if ws.Signaled() {
		return waitStatus{signaled: true, signal: int(ws.Signal())}, true
	}
	return waitStatus{status: ws.ExitStatus()}, true
}

// TrimTail matches shell command substitution: strip trailing newlines.
func TrimTail(s string) string {
	return strings.TrimRight(s, "\n")
}

func releaseTree(_ *osexec.Cmd) {
}

func timeoutExitCode() (int, bool) {
	return 0, false
}

type waitStatus struct {
	signal   int
	status   int
	signaled bool
}

var errNoProcess = watchdogError("no verify process")

type watchdogError string

func (e watchdogError) Error() string { return string(e) }

const sweepGrace = 2 * time.Second

const waitDelay = 2 * time.Second

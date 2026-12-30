//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package exec

import (
	"fmt"
	"os"
	osexec "os/exec"
	"strings"
	"syscall"
	"time"
)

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

const terminatePoll = 25 * time.Millisecond

func terminateGroup(cmd *osexec.Cmd, grace time.Duration) {
	if cmd.Process == nil {
		return
	}
	if grace > 0 && signalStop(cmd) && !groupOutlived(cmd.Process, grace) {
		return
	}
	_ = killGroup(cmd) //nolint:errcheck // no process left to report a kill failure to
}

func signalStop(cmd *osexec.Cmd) bool {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) == nil
}

func groupOutlived(leader *os.Process, grace time.Duration) bool {
	deadline := time.Now().Add(grace)
	for {
		if !membersLeft(leader) {
			return false
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return true
		}
		time.Sleep(min(remaining, terminatePoll))
	}
}

func sweepOrphans(cmd *osexec.Cmd) bool {
	if cmd.Process == nil || !groupOutlived(cmd.Process, sweepGrace) {
		return false
	}
	_ = killGroup(cmd) //nolint:errcheck // a survivor the kill cannot reach is still reported
	return true
}

// treeEnded waits until a killed group is gone. A kill is only sent, and a
// process inside a system call still finishes that call.
func treeEnded(cmd *osexec.Cmd) bool {
	return cmd.Process == nil || !groupOutlived(cmd.Process, sweepGrace)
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

// TrimTail strips trailing newlines, as shell command substitution does.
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

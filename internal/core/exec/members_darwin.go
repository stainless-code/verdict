package exec

import (
	"os"
	"slices"
	"unsafe"
)

const (
	// pgrpOnly is proc_listpids' PROC_PGRP_ONLY.
	pgrpOnly = 2
	// listSlack is the room for processes that join between the two calls.
	listSlack = 32
	pidBytes  = 4
)

// membersLeft reports whether a process of the leader's group still runs. The
// kernel lists an exited leader too, so that one is left out. A group that
// cannot be listed counts as one with a process left.
func membersLeft(leader *os.Process) bool {
	pids, err := groupPIDs(leader.Pid)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(pids, func(pid int32) bool {
		return pid != 0 && (int(pid) != leader.Pid || !leaderExited(leader))
	})
}

// groupPIDs lists the processes of the group pgid, zombies included.
func groupPIDs(pgid int) ([]int32, error) {
	size, _, errno := libSystemCall(procListpidsAddr, pgrpOnly, uintptr(pgid), 0, 0, 0, 0)
	if errno != 0 || int32(size) <= 0 { //nolint:gosec // G115: the call returns a C int
		return nil, watchdogError("list the process group")
	}
	pids := make([]int32, int(int32(size))/pidBytes+listSlack) //nolint:gosec // G115: as above
	filled, _, errno := libSystemCall(procListpidsAddr, pgrpOnly, uintptr(pgid),
		uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)*pidBytes), 0, 0)
	if errno != 0 || int32(filled) < 0 { //nolint:gosec // G115: as above
		return nil, watchdogError("list the process group")
	}
	return pids[:int(int32(filled))/pidBytes], nil //nolint:gosec // G115: as above
}

package exec

import (
	"os"
	"slices"
	"unsafe"
)

const (
	pgrpOnly  = 2
	listSlack = 32
	pidBytes  = 4
)

func membersLeft(leader *os.Process) bool {
	pids, err := listPIDs(pgrpOnly, leader.Pid)
	if err != nil {
		return true
	}
	return slices.ContainsFunc(pids, func(pid int32) bool {
		return pid != 0 && (int(pid) != leader.Pid || !leaderExited(leader))
	})
}

// proc_listpids includes zombies, an exited leader among them.
func listPIDs(kind uintptr, info int) ([]int32, error) {
	size, _, errno := libSystemCall(procListpidsAddr, kind, uintptr(info), 0, 0, 0, 0)
	if errno != 0 || int32(size) <= 0 { //nolint:gosec // G115: the call returns a C int
		return nil, watchdogError("list the processes")
	}
	pids := make([]int32, int(int32(size))/pidBytes+listSlack) //nolint:gosec // G115: as above
	filled, _, errno := libSystemCall(procListpidsAddr, kind, uintptr(info),
		uintptr(unsafe.Pointer(&pids[0])), uintptr(len(pids)*pidBytes), 0, 0)
	if errno != 0 || int32(filled) < 0 { //nolint:gosec // G115: as above
		return nil, watchdogError("list the processes")
	}
	return pids[:int(int32(filled))/pidBytes], nil //nolint:gosec // G115: as above
}

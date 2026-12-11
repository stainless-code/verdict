package exec

import "os"

func membersLeft(leader *os.Process) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return true
	}
	page := int64(os.Getpagesize())
	readable := false
	for _, entry := range entries {
		row, ok := readStat(entry.Name(), page)
		if ok && row.pgid == leader.Pid {
			return true
		}
		readable = readable || ok
	}
	return !readable
}

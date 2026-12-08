package exec

import "os"

// membersLeft reports whether a process of the leader's group still runs. The
// listing leaves out an exited leader, which kill(2) would still answer for. A
// group that cannot be listed counts as one with a process left.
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

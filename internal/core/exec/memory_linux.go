package exec

import (
	"bytes"
	"context"
	"os"
	"strconv"
	"strings"
)

// The fields of /proc/<pid>/stat after the parenthesised command name, which
// starts at the state.
const (
	statState = 0
	statPPID  = 1
	statPGRP  = 2
	statStart = 19
	statRSS   = 21
)

const (
	kibibyte = 1024
	decimal  = 10
	int64Bit = 64
)

// processTable reads every live process from /proc.
func processTable(ctx context.Context) ([]processRow, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, watchdogError("read /proc: " + err.Error())
	}
	page := int64(os.Getpagesize())
	rows := make([]processRow, 0, len(entries))
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if row, ok := readStat(entry.Name(), page); ok {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, watchdogError("/proc lists no readable process")
	}
	return rows, nil
}

// readStat reads the process /proc lists as name, false for any other entry
// and for a process that is over.
func readStat(name string, page int64) (processRow, bool) {
	pid, err := strconv.Atoi(name)
	if err != nil {
		return processRow{}, false
	}
	fields := statFields("/proc/" + name + "/stat")
	if fields == nil {
		// The process ended between the listing and the read.
		return processRow{}, false
	}
	if over(fields) {
		// A process whose first thread has exited reads as over, and holds no
		// memory here, while its other threads run on.
		rss, running := runningThread("/proc/" + name + "/task")
		if !running {
			return processRow{}, false
		}
		fields[statRSS] = rss
	}
	return parseStat(pid, fields, page)
}

// statFields are the fields of a stat file from the state on, nil when there is
// none to read.
func statFields(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	// The command name may itself hold spaces and parentheses.
	_, after, found := bytes.CutLast(raw, []byte(")"))
	if !found {
		return nil
	}
	if fields := strings.Fields(string(after)); len(fields) > statRSS {
		return fields
	}
	return nil
}

func over(fields []string) bool { return fields[statState] == "Z" || fields[statState] == "X" }

// runningThread is the resident pages of the process whose threads are listed
// in tasks, as one still running shows them, false when none is.
func runningThread(tasks string) (string, bool) {
	threads, err := os.ReadDir(tasks)
	if err != nil {
		return "", false
	}
	for _, thread := range threads {
		if fields := statFields(tasks + "/" + thread.Name() + "/stat"); fields != nil && !over(fields) {
			return fields[statRSS], true
		}
	}
	return "", false
}

func parseStat(pid int, fields []string, page int64) (processRow, bool) {
	ppid, err1 := strconv.Atoi(fields[statPPID])
	pgid, err2 := strconv.Atoi(fields[statPGRP])
	pages, err3 := strconv.ParseInt(fields[statRSS], decimal, int64Bit)
	if err1 != nil || err2 != nil || err3 != nil {
		return processRow{}, false
	}
	return processRow{pid: pid, ppid: ppid, pgid: pgid, rss: pages * page, identity: fields[statStart]}, true
}

// swappedBytes is what pid has in swap, which its resident pages leave out: a
// program can push its own memory there.
func swappedBytes(pid int) int64 {
	status, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	return swapOf(status)
}

// swapOf reads the VmSwap line of a status file, 0 for one without it.
func swapOf(status []byte) int64 {
	_, after, found := bytes.Cut(status, []byte("\nVmSwap:"))
	if !found {
		return 0
	}
	line, _, _ := bytes.Cut(after, []byte("\n"))
	fields := strings.Fields(string(line))
	if len(fields) == 0 {
		return 0
	}
	kib, err := strconv.ParseInt(fields[0], decimal, int64Bit)
	if err != nil {
		return 0
	}
	return kib * kibibyte
}

// findProcess is a variable so a test can stand for a kernel without pidfds.
var findProcess = os.FindProcess

// pinProcess is the kill of the process listed as pid with identity, its start
// time in ticks since boot. The
// handle is a pidfd, which a later process given the number does not answer;
// the start time, read again once it is held, shows whose it is. Without a
// pidfd there is no kill here, since it would go by number to whatever had it
// by then: the group kill and the namespace's teardown still end a sandbox.
func pinProcess(pid int, identity string, _ *launchMark) func(context.Context) {
	none := func(context.Context) {}
	handle, err := findProcess(pid)
	if err != nil || handle.WithHandle(func(uintptr) {}) != nil {
		return none
	}
	if row, ok := readStat(strconv.Itoa(pid), 1); !ok || row.identity != identity {
		return none
	}
	return func(context.Context) { _ = handle.Kill() } //nolint:errcheck // already gone is the goal
}

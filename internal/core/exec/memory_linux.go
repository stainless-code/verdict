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

// readStat reads the process /proc lists as name, false for any other entry.
func readStat(name string, page int64) (processRow, bool) {
	pid, err := strconv.Atoi(name)
	if err != nil {
		return processRow{}, false
	}
	raw, err := os.ReadFile("/proc/" + name + "/stat")
	if err != nil {
		// The process ended between the listing and the read.
		return processRow{}, false
	}
	return parseStat(pid, raw, page)
}

func parseStat(pid int, raw []byte, page int64) (processRow, bool) {
	// The command name may itself hold spaces and parentheses.
	_, after, found := bytes.CutLast(raw, []byte(")"))
	if !found {
		return processRow{}, false
	}
	fields := strings.Fields(string(after))
	if len(fields) <= statRSS || fields[statState] == "Z" {
		return processRow{}, false
	}
	ppid, err1 := strconv.Atoi(fields[statPPID])
	pgid, err2 := strconv.Atoi(fields[statPGRP])
	pages, err3 := strconv.ParseInt(fields[statRSS], decimal, int64Bit)
	if err1 != nil || err2 != nil || err3 != nil {
		return processRow{}, false
	}
	return processRow{pid: pid, ppid: ppid, pgid: pgid, rss: pages * page, started: fields[statStart]}, true
}

// pinProcess is the kill of the process listed as pid started at started. The
// handle is a pidfd, which a later process given the number does not answer;
// the start time, read again once it is held, shows whose it is.
func pinProcess(pid int, started string, _ *launchMark) func(context.Context) {
	none := func(context.Context) {}
	handle, err := os.FindProcess(pid)
	if err != nil {
		return none
	}
	if row, ok := readStat(strconv.Itoa(pid), 1); !ok || row.started != started {
		return none
	}
	return func(context.Context) { _ = handle.Kill() } //nolint:errcheck // already gone is the goal
}

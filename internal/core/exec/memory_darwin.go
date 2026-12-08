package exec

import (
	"context"
	osexec "os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The columns processTable asks ps for.
const (
	psPID = iota
	psPPID
	psPGID
	psRSS
	psState
	// psStarted begins the start time, which spans the rest of the line.
	psStarted
)

const (
	kibibyte = 1024
	decimal  = 10
	int64Bit = 64
)

// processTable reads every live process through ps, by its absolute path so a
// PATH entry cannot stand in for it.
func processTable(ctx context.Context) ([]processRow, error) {
	out, err := osexec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,pgid=,rss=,state=,lstart=").Output()
	if err != nil {
		return nil, watchdogError("run ps: " + err.Error())
	}
	var rows []processRow
	for line := range strings.Lines(string(out)) {
		if row, ok := parsePS(line); ok {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, watchdogError("ps lists no process")
	}
	return rows, nil
}

func parsePS(line string) (processRow, bool) {
	fields := strings.Fields(line)
	if len(fields) <= psStarted || strings.HasPrefix(fields[psState], "Z") {
		return processRow{}, false
	}
	var numbers [psState]int64
	for i := range numbers {
		n, err := strconv.ParseInt(fields[i], decimal, int64Bit)
		if err != nil {
			return processRow{}, false
		}
		numbers[i] = n
	}
	return processRow{
		pid: int(numbers[psPID]), ppid: int(numbers[psPPID]), pgid: int(numbers[psPGID]),
		rss: numbers[psRSS] * kibibyte, started: strings.Join(fields[psStarted:], " "),
	}, true
}

// pinProcess is the kill of the process listed as pid started at started. macOS
// gives no handle on a process that is not a child, so right before the signal
// the number must still be under the launch's mark, or started when it did.
func pinProcess(pid int, started string, mark *launchMark) func(context.Context) {
	return func(ctx context.Context) {
		if mark.holds(pid) || startedAt(ctx, pid) == started {
			_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // already gone is the goal
		}
	}
}

// startedAt is when the process pid started, "" when there is none.
func startedAt(ctx context.Context, pid int) string {
	// A run that is being ended still has this to ask.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	number := strconv.Itoa(pid)
	out, err := osexec.CommandContext(ctx, "/bin/ps", "-o", "lstart=", "-p", number).Output()
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(out)), " ")
}

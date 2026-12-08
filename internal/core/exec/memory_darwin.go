package exec

import (
	"context"
	osexec "os/exec"
	"strconv"
	"strings"
)

// The columns processTable asks ps for.
const (
	psPID = iota
	psPPID
	psPGID
	psRSS
	psState
	psColumns
)

const (
	kibibyte = 1024
	decimal  = 10
	int64Bit = 64
)

// processTable reads every live process through ps, by its absolute path so a
// PATH entry cannot stand in for it.
func processTable(ctx context.Context) ([]processRow, error) {
	out, err := osexec.CommandContext(ctx, "/bin/ps", "-axo", "pid=,ppid=,pgid=,rss=,state=").Output()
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
	if len(fields) < psColumns || strings.HasPrefix(fields[psState], "Z") {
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
		rss: numbers[psRSS] * kibibyte,
	}, true
}

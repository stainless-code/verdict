package exec

import (
	"cmp"
	"context"
	osexec "os/exec"
	"slices"
	"time"
)

// The cap is sampled: macOS enforces no memory resource limit.
const memorySample = 100 * time.Millisecond

const memoryFailures = 3

// A PID namespace is torn down just after its first process reports.
const escapeGrace = 500 * time.Millisecond

const escapePoll = memorySample / 4

type processRow struct {
	identity        string
	pid, ppid, pgid int
	rss             int64
}

type processReader func(context.Context) ([]processRow, error)

type member struct {
	kill     func(context.Context)
	identity string
	pgid     int
}

type memoryReport struct {
	exceeded, unmeasured, escaped bool
}

type memoryWatch struct {
	members  map[int]member
	mark     *launchMark
	others   map[int]string
	read     processReader
	swapped  func(pid int) int64
	halt     func()
	report   memoryReport
	every    time.Duration
	root     int
	capBytes int64
	failures int
}

func watchMemory(ctx context.Context, proc *osexec.Cmd, w *memoryWatch) (stop func() memoryReport) {
	if w.capBytes <= 0 {
		return func() memoryReport { return memoryReport{} }
	}
	w.root, w.members, w.others = proc.Process.Pid, map[int]member{}, map[int]string{}
	done := make(chan struct{})
	ended := make(chan struct{})
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer close(ended)
		ticker := time.NewTicker(cmp.Or(w.every, memorySample))
		defer ticker.Stop()
		w.sample(ctx)
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				w.sample(ctx)
			}
		}
	}()
	return func() memoryReport {
		close(done)
		<-ended
		w.endEscaped(ctx)
		return w.report
	}
}

func readProcesses(ctx context.Context, read processReader) ([]processRow, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return read(ctx)
}

func (w *memoryWatch) sample(ctx context.Context) {
	rows, err := readProcesses(ctx, w.read)
	switch {
	case err != nil:
		w.failures++
		w.report.unmeasured = w.report.unmeasured || w.failures >= memoryFailures && !w.report.exceeded
	default:
		w.failures = 0
		w.report.exceeded = w.total(rows) > w.capBytes && !w.report.unmeasured || w.report.exceeded
	}
	if w.report.exceeded || w.report.unmeasured {
		w.halt()
		w.killMembers(ctx)
	}
}

func (w *memoryWatch) total(rows []processRow) int64 {
	children := map[int][]int{}
	byPID := make(map[int]processRow, len(rows))
	var queue []int
	for _, row := range rows {
		byPID[row.pid] = row
		children[row.ppid] = append(children[row.ppid], row.pid)
		if w.holds(row) {
			queue = append(queue, row.pid)
		}
	}
	return w.walk(byPID, children, queue)
}

func (w *memoryWatch) holds(row processRow) bool {
	return row.pid == w.root || row.pgid == w.root || w.stays(row) || w.marked(row)
}

func (w *memoryWatch) stays(row processRow) bool {
	m, known := w.members[row.pid]
	return known && m.identity == row.identity && m.pgid == row.pgid
}

func (w *memoryWatch) marked(row processRow) bool {
	if w.mark == nil {
		return false
	}
	if identity, ruledOut := w.others[row.pid]; ruledOut && identity == row.identity {
		return false
	}
	if w.mark.holds(row.pid) {
		return true
	}
	w.others[row.pid] = row.identity
	return false
}

func (w *memoryWatch) member(row processRow) member {
	m, known := w.members[row.pid]
	if !known || m.identity != row.identity {
		m = member{identity: row.identity, kill: pinProcess(row.pid, row.identity, w.mark)}
		if w.mark.learn(row.pid, row.identity) {
			clear(w.others)
		}
	}
	m.pgid = row.pgid
	return m
}

func (w *memoryWatch) walk(byPID map[int]processRow, children map[int][]int, queue []int) int64 {
	members := map[int]member{}
	swapped := w.swapped
	if swapped == nil {
		swapped = swappedBytes
	}
	var total int64
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if _, counted := members[pid]; counted {
			continue
		}
		row := byPID[pid]
		members[pid] = w.member(row)
		total += row.rss + swapped(pid)
		queue = append(queue, children[pid]...)
	}
	w.members = members
	return total
}

func (w *memoryWatch) killMembers(ctx context.Context) {
	for _, m := range w.members {
		m.kill(ctx)
	}
}

func (w *memoryWatch) endEscaped(ctx context.Context) {
	rows, err := w.settle(ctx)
	switch {
	case err != nil:
		w.report.unmeasured = true
	case rows != nil:
		w.report.escaped = true
		w.total(rows)
	default:
		return
	}
	w.killMembers(ctx)
}

func (w *memoryWatch) settle(ctx context.Context) ([]processRow, error) {
	failures := 0
	for deadline := time.Now().Add(escapeGrace); ; time.Sleep(escapePoll) {
		rows, err := readProcesses(ctx, w.read)
		switch {
		case err != nil:
			if failures++; failures >= memoryFailures {
				return nil, err
			}
		case !w.outside(rows):
			return nil, nil
		case !time.Now().Before(deadline):
			return rows, nil
		default:
			failures = 0
		}
	}
}

func (w *memoryWatch) outside(rows []processRow) bool {
	return slices.ContainsFunc(rows, func(row processRow) bool {
		return row.pgid != w.root && (w.stays(row) || w.marked(row))
	})
}

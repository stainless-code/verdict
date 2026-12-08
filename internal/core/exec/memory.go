package exec

import (
	"context"
	"os"
	osexec "os/exec"
	"slices"
	"time"
)

// memorySample is the gap between two reads of a capped tree's memory. The cap
// is sampled because macOS enforces no memory resource limit.
const memorySample = 100 * time.Millisecond

// memoryFailures is how many reads in a row may fail before the tree is killed
// as unmeasurable.
const memoryFailures = 3

// escapeGrace is how long a process outside the leader's group may take to go
// away after the leader: a PID namespace is torn down just after its first
// process reports.
const escapeGrace = 500 * time.Millisecond

// escapePoll is the gap between two looks for a process that has yet to go.
const escapePoll = memorySample / 4

// processRow is one live process as the sampler reads it.
type processRow struct {
	pid, ppid, pgid int
	rss             int64
}

// memoryReport is what the watcher saw of a capped tree.
type memoryReport struct {
	// exceeded and unmeasured report why the watcher killed the tree, and
	// escaped that a process outside the leader's group outlived the leader.
	exceeded, unmeasured, escaped bool
}

// memoryWatch samples one capped tree until stopped.
type memoryWatch struct {
	// members maps each process of the tree to its group, so one that left
	// the tree after its parent exited is still counted.
	members  map[int]int
	report   memoryReport
	root     int
	capBytes int64
	failures int
}

// watchMemory bounds proc's tree at capBytes, and does nothing without a cap.
// stop ends the sampling, kills whatever left the leader's group and still
// runs, and reports. Call it once the leader is collected and its group swept.
func watchMemory(ctx context.Context, proc *osexec.Cmd, capBytes int64) (stop func() memoryReport) {
	if capBytes <= 0 {
		return func() memoryReport { return memoryReport{} }
	}
	w := &memoryWatch{root: proc.Process.Pid, capBytes: capBytes, members: map[int]int{}}
	done := make(chan struct{})
	ended := make(chan struct{})
	// The tree is still measured, and what escaped ended, once ctx is done.
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer close(ended)
		ticker := time.NewTicker(memorySample)
		defer ticker.Stop()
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

func readProcesses(ctx context.Context) ([]processRow, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return processTable(ctx)
}

func (w *memoryWatch) sample(ctx context.Context) {
	if w.report.exceeded || w.report.unmeasured {
		w.killMembers()
		return
	}
	rows, err := readProcesses(ctx)
	if err != nil {
		w.failures++
		if w.failures >= memoryFailures {
			w.report.unmeasured = true
			w.killMembers()
		}
		return
	}
	w.failures = 0
	if w.total(rows) > w.capBytes {
		w.report.exceeded = true
		w.killMembers()
	}
}

// total records the tree as rows show it and sums its resident memory: the
// leader's group, every member of the last reading, and every process
// descended from one of those.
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

// holds reports whether row belongs to the tree on its own account: the
// leader, its group, or a member of the last reading still in the same group.
func (w *memoryWatch) holds(row processRow) bool {
	pgid, known := w.members[row.pid]
	return row.pid == w.root || row.pgid == w.root || known && pgid == row.pgid
}

// walk records queue and its descendants as the members and sums them.
func (w *memoryWatch) walk(byPID map[int]processRow, children map[int][]int, queue []int) int64 {
	members := map[int]int{}
	var total int64
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if _, counted := members[pid]; counted {
			continue
		}
		row := byPID[pid]
		members[pid] = row.pgid
		total += row.rss
		queue = append(queue, children[pid]...)
	}
	w.members = members
	return total
}

// killMembers kills every process of the last reading. The group kill alone
// misses one that started a session of its own.
func (w *memoryWatch) killMembers() {
	for pid := range w.members {
		if p, err := os.FindProcess(pid); err == nil {
			_ = p.Kill() //nolint:errcheck // already gone is the goal
		}
	}
}

// endEscaped kills the members that left the leader's group and outlived it.
func (w *memoryWatch) endEscaped(ctx context.Context) {
	for deadline := time.Now().Add(escapeGrace); ; time.Sleep(escapePoll) {
		rows, err := readProcesses(ctx)
		if err != nil || !w.outside(rows) {
			return
		}
		if time.Now().Before(deadline) {
			continue
		}
		w.report.escaped = true
		w.total(rows)
		w.killMembers()
		return
	}
}

// outside reports whether a member that left the leader's group still runs.
func (w *memoryWatch) outside(rows []processRow) bool {
	return slices.ContainsFunc(rows, func(row processRow) bool {
		pgid, known := w.members[row.pid]
		return known && pgid == row.pgid && pgid != w.root
	})
}

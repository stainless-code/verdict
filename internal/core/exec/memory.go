package exec

import (
	"cmp"
	"context"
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

// processRow is one live process as the sampler reads it. identity tells it
// from a later process given the same number.
type processRow struct {
	identity        string
	pid, ppid, pgid int
	rss             int64
}

// processReader lists every live process, as [processTable] does.
type processReader func(context.Context) ([]processRow, error)

// member is one process of a capped tree.
type member struct {
	// kill ends that process, and no later one given its number.
	kill     func(context.Context)
	identity string
	pgid     int
}

// memoryReport is what the watcher saw of a capped tree.
type memoryReport struct {
	// exceeded and unmeasured report why the watcher killed the tree, and
	// escaped that a process outside the leader's group outlived the leader.
	exceeded, unmeasured, escaped bool
}

// memoryWatch samples one capped tree until stopped.
type memoryWatch struct {
	// members is the tree as last read, so one that left it after its parent
	// exited is still counted.
	members map[int]member
	// mark finds a process of a sandbox launch that left the tree before any
	// reading saw it, and others are those it ruled out, by start time: a later
	// process given the number is asked about again.
	mark   *launchMark
	others map[int]string
	read   processReader
	// swapped is what a member holds in swap, [swappedBytes] when nil.
	swapped func(pid int) int64
	// halt ends the leader's group while the leader runs, with or without a
	// reading.
	halt   func()
	report memoryReport
	// every is the gap between two samples, [memorySample] when zero.
	every    time.Duration
	root     int
	capBytes int64
	failures int
}

// watchMemory bounds proc's tree at w.capBytes, and does nothing without a
// cap. stop ends the sampling, kills whatever left the leader's group and still
// runs, and reports. Call it once the leader's group is swept and before the
// leader is collected: the tree is known by the leader's number until then.
func watchMemory(ctx context.Context, proc *osexec.Cmd, w *memoryWatch) (stop func() memoryReport) {
	if w.capBytes <= 0 {
		return func() memoryReport { return memoryReport{} }
	}
	w.root, w.members, w.others = proc.Process.Pid, map[int]member{}, map[int]string{}
	done := make(chan struct{})
	ended := make(chan struct{})
	// The tree is still measured, and what escaped ended, once ctx is done.
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer close(ended)
		ticker := time.NewTicker(cmp.Or(w.every, memorySample))
		defer ticker.Stop()
		// At once: a tree can pass its cap and move before the first tick.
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

// sample reads the tree once and ends it when it is over the cap, or can no
// longer be measured. It goes on reading after that, for what was forked since.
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

// total records the tree as rows show it and sums its memory, swap included:
// the leader's group, every member of the last reading, every process of a
// sandbox launch, and every process descended from one of those.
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
// leader, its group, a member of the last reading still in the same group, or
// a process under the launch's mark.
func (w *memoryWatch) holds(row processRow) bool {
	return row.pid == w.root || row.pgid == w.root || w.stays(row) || w.marked(row)
}

// stays reports a member of the last reading that is the same process, in the
// same group.
func (w *memoryWatch) stays(row processRow) bool {
	m, known := w.members[row.pid]
	return known && m.identity == row.identity && m.pgid == row.pgid
}

// marked asks the mark about row's process once: it is under the launch's
// profile or in its namespace from its first moment or never.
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

// member is the record of row's process: the one already held while it is the
// same process, and else a new one.
func (w *memoryWatch) member(row processRow) member {
	m, known := w.members[row.pid]
	if !known || m.identity != row.identity {
		m = member{identity: row.identity, kill: pinProcess(row.pid, row.identity, w.mark)}
		if w.mark.learn(row.pid, row.identity) {
			// A new namespace changes the answer for those ruled out.
			clear(w.others)
		}
	}
	m.pgid = row.pgid
	return m
}

// walk records queue and its descendants as the members and sums them.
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

// killMembers kills every process of the last reading. The group kill alone
// misses one that started a session of its own.
func (w *memoryWatch) killMembers(ctx context.Context) {
	for _, m := range w.members {
		m.kill(ctx)
	}
}

// endEscaped kills the members that left the leader's group and outlived it.
// A tree that cannot be read at the end is unmeasured: nothing shows it is
// gone.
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

// settle gives the members that left the leader's group a moment to end, and
// returns the listing that still shows one, nil when they are gone.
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

// outside reports whether a member that left the leader's group still runs.
func (w *memoryWatch) outside(rows []processRow) bool {
	return slices.ContainsFunc(rows, func(row processRow) bool {
		return row.pgid != w.root && (w.stays(row) || w.marked(row))
	})
}

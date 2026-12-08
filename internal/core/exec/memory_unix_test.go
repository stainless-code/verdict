//go:build linux || darwin

package exec

import (
	"context"
	"math"
	"os"
	osexec "os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
)

// memoryHelper selects what the re-executed test binary does.
const memoryHelper = "VERDICT_MEMORY_HELPER"

// TestMemoryHelperProcess is the child of the tests below, not a test.
func TestMemoryHelperProcess(*testing.T) {
	switch os.Getenv(memoryHelper) {
	case "hog":
		hold := make([]byte, 400<<20)
		for i := 0; i < len(hold); i += 4096 {
			hold[i] = 1
		}
		time.Sleep(20 * time.Second)
		os.Exit(int(hold[0]))
	case "escape":
		child := osexec.CommandContext(context.Background(), "/bin/sleep", "20")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString(strconv.Itoa(child.Process.Pid) + "\n")
		// Long enough for the sampler to see the child under this process.
		time.Sleep(time.Second)
		os.Exit(0)
	case "exit":
		os.Exit(0)
	case "hang":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
}

func memoryCommand(mode string, capBytes int64) *core.Command {
	return &core.Command{
		Argv:      []string{os.Args[0], "-test.run=^TestMemoryHelperProcess$"},
		Env:       []string{memoryHelper + "=" + mode},
		MemoryCap: capBytes,
	}
}

func TestMemoryCapKillsTheTreeThatPassesIt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	res, err := Watchdog{}.Run(ctx, memoryCommand("hog", 200<<20))
	if err != nil {
		t.Fatal(err)
	}
	if !res.MemoryExceeded || res.MemoryUnmeasured || res.TimedOut || res.ExitCode != 137 {
		t.Errorf("result = exceeded %t unmeasured %t timedOut %t exit %d, want only exceeded, exit 137",
			res.MemoryExceeded, res.MemoryUnmeasured, res.TimedOut, res.ExitCode)
	}
}

func TestMemoryCapLeavesASmallTreeAlone(t *testing.T) {
	res, err := Watchdog{}.Run(t.Context(), memoryCommand("exit", 200<<20))
	if err != nil {
		t.Fatal(err)
	}
	if res.MemoryExceeded || res.MemoryUnmeasured || res.TimedOut || res.ExitCode != 0 {
		t.Errorf("result = %+v, want a clean exit", res)
	}
}

func TestMemoryCapEndsAProcessThatLeftTheGroup(t *testing.T) {
	res, err := Watchdog{}.Run(t.Context(), memoryCommand("escape", 1<<30))
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || !res.Decoy {
		t.Errorf("timedOut %t decoy %t, want both true for a tree that outlived its leader", res.TimedOut, res.Decoy)
	}
	line, _, _ := strings.Cut(res.Stdout, "\n")
	pid, err := strconv.Atoi(line)
	if err != nil {
		t.Fatalf("no child pid in %q", res.Stdout)
	}
	for deadline := time.Now().Add(5 * time.Second); running(t, pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
	}
}

func running(t *testing.T, pid int) bool {
	t.Helper()
	rows, err := processTable(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(rows, func(row processRow) bool { return row.pid == pid })
}

// readsOnce lists the processes for the first call, the preflight, and fails
// every one after it.
func readsOnce() processReader {
	var calls atomic.Int32
	return func(ctx context.Context) ([]processRow, error) {
		if calls.Add(1) > 1 {
			return nil, watchdogError("no listing")
		}
		return processTable(ctx)
	}
}

func TestATreeNeverReadIsEnded(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	res, err := Watchdog{table: readsOnce()}.Run(ctx, memoryCommand("hang", 1<<30))
	if err != nil {
		t.Fatal(err)
	}
	if !res.MemoryUnmeasured || res.TimedOut || res.ExitCode != 137 {
		t.Errorf("result = unmeasured %t timedOut %t exit %d, want unmeasured, exit 137, long before the budget",
			res.MemoryUnmeasured, res.TimedOut, res.ExitCode)
	}
}

func TestAnUnreadableEndIsUnmeasured(t *testing.T) {
	t.Parallel()
	killed := false
	w := &memoryWatch{
		read:    func(context.Context) ([]processRow, error) { return nil, watchdogError("no listing") },
		members: map[int]member{500: {kill: func(context.Context) { killed = true }, pgid: 500}},
	}
	w.endEscaped(t.Context())
	if !w.report.unmeasured || !killed {
		t.Errorf("unmeasured %t killed %t, want both", w.report.unmeasured, killed)
	}
}

// TestAReusedNumberIsNotTheMember pins that a later process given a member's
// number is neither counted nor signaled.
func TestAReusedNumberIsNotTheMember(t *testing.T) {
	t.Parallel()
	w := &memoryWatch{root: 1000, members: map[int]member{500: {identity: "then", pgid: 500}}}
	if total := w.total([]processRow{{pid: 500, ppid: 1, pgid: 500, rss: 7, identity: "now"}}); total != 0 {
		t.Errorf("total = %d, want the stranger left out", total)
	}

	child := osexec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	rows, err := processTable(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rows, func(row processRow) bool { return row.pid == child.Process.Pid })
	if i < 0 || rows[i].identity == "" {
		t.Fatalf("the child is not listed with an identity (index %d)", i)
	}
	pinProcess(child.Process.Pid, "some other process", nil)(t.Context())
	select {
	case err := <-exited:
		t.Fatalf("the process of another identity was ended: %v", err)
	case <-time.After(time.Second):
	}
	pinProcess(child.Process.Pid, rows[i].identity, nil)(t.Context())
	select {
	case err := <-exited:
		t.Logf("ended: %v", err)
	case <-time.After(10 * time.Second):
		t.Error("the listed process was not ended")
	}
}

// TestTheTotalCountsWhatIsSwappedOut pins that memory a member has pushed to
// swap stays in the total.
func TestTheTotalCountsWhatIsSwappedOut(t *testing.T) {
	t.Parallel()
	w := &memoryWatch{root: 1000, swapped: func(pid int) int64 { return int64(pid) }}
	rows := []processRow{{pid: 1000, ppid: 1, pgid: 1000, rss: 7, identity: "then"}}
	if total := w.total(rows); total != 1007 {
		t.Errorf("total = %d, want the 7 resident and the 1000 swapped", total)
	}
}

// TestTheFirstSampleIsTakenAtOnce pins that a tree is read before the first
// tick: it can pass its cap, or leave its leader's tree, within one.
func TestTheFirstSampleIsTakenAtOnce(t *testing.T) {
	t.Parallel()
	proc := osexec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := proc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = proc.Process.Kill() //nolint:errcheck // best-effort reap
		_ = proc.Wait()         //nolint:errcheck // it was just killed
	}()
	halted := make(chan struct{})
	halt := sync.OnceFunc(func() { close(halted) })
	var calls atomic.Int32
	stop := watchMemory(t.Context(), proc, &memoryWatch{
		capBytes: 1, every: time.Hour, halt: halt,
		read: func(context.Context) ([]processRow, error) {
			if calls.Add(1) > 1 {
				return nil, nil
			}
			// A number no process has, so nothing here is signaled.
			return []processRow{{pid: math.MaxInt32, pgid: proc.Process.Pid, rss: 2, identity: "then"}}, nil
		},
	})
	defer stop()
	select {
	case <-halted:
	case <-time.After(10 * time.Second):
		t.Error("the tree was not read before the first tick")
	}
}

// TestLeftRunning pins what each way of ending a launch's leftovers reads as.
func TestLeftRunning(t *testing.T) {
	t.Parallel()
	broken := watchdogError("no listing")
	for name, tc := range map[string]struct {
		err                      error
		swept, capped            bool
		wantLeft, wantUnmeasured bool
	}{
		"nothing":                 {capped: true},
		"swept from an agent":     {swept: true},
		"swept from a capped one": {swept: true, capped: true, wantLeft: true},
		"unswept agent":           {err: broken, wantLeft: true},
		"unswept capped one":      {err: broken, capped: true, wantLeft: true, wantUnmeasured: true},
	} {
		var memory memoryReport
		left := leftRunning(&memory, tc.swept, tc.err, tc.capped)
		if left != tc.wantLeft || memory.unmeasured != tc.wantUnmeasured {
			t.Errorf("%s: left %t unmeasured %t, want %t %t", name, left, memory.unmeasured, tc.wantLeft, tc.wantUnmeasured)
		}
	}
}

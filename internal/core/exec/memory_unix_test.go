//go:build linux || darwin

package exec

import (
	"context"
	"os"
	osexec "os/exec"
	"slices"
	"strconv"
	"strings"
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

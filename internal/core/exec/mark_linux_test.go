package exec

import (
	"context"
	"os"
	osexec "os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// hog is a perl program that leaves its session and parent at once, then holds
// 400 MiB.
const hog = `fork and exit; setsid; fork and exit; my $x = "a" x (400<<20); sleep 60`

// ancestryLost lists the processes with no parent below the leader's own
// children, as a listing shows a tree whose parents ended while it was read.
func ancestryLost(ctx context.Context) ([]processRow, error) {
	rows, err := processTable(ctx)
	ours := map[int]bool{os.Getpid(): true}
	for _, row := range rows {
		if row.ppid == os.Getpid() {
			ours[row.pid] = true
		}
	}
	for i := range rows {
		if !ours[rows[i].ppid] {
			rows[i].ppid = 0
		}
	}
	return rows, err
}

// TestMemoryCapCountsTheNamespace pins that a process of the sandbox's PID
// namespace is counted with nothing but the namespace to tie it to the launch.
func TestMemoryCapCountsTheNamespace(t *testing.T) {
	if err := testenv.BwrapProbe(t.Context()); err != nil {
		testenv.SkipMechanismf(t, "bubblewrap cannot run here: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	res, err := Watchdog{table: ancestryLost}.Run(ctx, &core.Command{
		Argv: []string{
			"bwrap", "--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--unshare-pid",
			"--new-session", "--die-with-parent", "--",
			"sh", "-c", `perl -MPOSIX=setsid -e "$1" </dev/null >/dev/null 2>&1; sleep 30`, "sh", hog,
		},
		MemoryCap: 200 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.MemoryExceeded || res.ExitCode != 137 {
		t.Errorf("result = exceeded %t timedOut %t exit %d, want exceeded, exit 137",
			res.MemoryExceeded, res.TimedOut, res.ExitCode)
	}
}

// firstThreadExits leaves a process whose first thread is over while another
// holds 400 MiB: /proc lists such a process as a zombie with no memory.
const firstThreadExits = `
import ctypes, os, threading, time
def hold():
    time.sleep(0.3)
    x = bytearray(400 << 20)
    for i in range(0, len(x), 4096):
        x[i] = 1
    time.sleep(60)
    os._exit(0)
threading.Thread(target=hold).start()
ctypes.CDLL(None).pthread_exit(None)
`

func TestMemoryCapCountsAProcessWhoseFirstThreadExited(t *testing.T) {
	python, err := osexec.LookPath("python3")
	if err != nil {
		testenv.SkipMechanismf(t, "no python3: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	res, err := Watchdog{}.Run(ctx, &core.Command{
		Argv:      []string{python, "-I", "-c", firstThreadExits},
		MemoryCap: 200 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.MemoryExceeded || res.ExitCode != 137 {
		t.Errorf("result = exceeded %t timedOut %t exit %d, want exceeded, exit 137",
			res.MemoryExceeded, res.TimedOut, res.ExitCode)
	}
}

// TestNoKillByNumberWithoutAPidfd pins that a kernel with no pidfds gets no
// kill for a process verdict could only name by its number.
func TestNoKillByNumberWithoutAPidfd(t *testing.T) {
	child := osexec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	defer func() {
		_ = child.Process.Kill() //nolint:errcheck // best-effort reap
		<-exited                 //nolint:errcheck // it was just killed
	}()
	row, alive := readStat(strconv.Itoa(child.Process.Pid), 1)
	if !alive {
		t.Fatal("the child is not listed")
	}
	kept := findProcess
	findProcess = func(pid int) (*os.Process, error) { return &os.Process{Pid: pid}, nil }
	defer func() { findProcess = kept }()
	pinProcess(child.Process.Pid, row.identity, nil)(t.Context())
	select {
	case err := <-exited:
		exited <- err
		t.Fatalf("a process was killed by its number: %v", err)
	case <-time.After(time.Second):
	}
}

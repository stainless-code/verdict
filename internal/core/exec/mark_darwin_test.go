package exec

import (
	"context"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
)

// sandboxHelper selects what the re-executed test binary does under
// sandbox-exec.
const sandboxHelper = "VERDICT_SANDBOX_HELPER"

// TestSandboxHelperProcess is the child of the tests below, not a test.
func TestSandboxHelperProcess(*testing.T) {
	switch os.Getenv(sandboxHelper) {
	case "daemon":
		daemon()
	case "orphans-a-hog":
		between := osexec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestSandboxHelperProcess$")
		between.Env = []string{sandboxHelper + "=between"}
		between.Stdout = os.Stdout
		if err := between.Run(); err != nil {
			os.Exit(3)
		}
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "between":
		hog := osexec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestSandboxHelperProcess$")
		hog.Env = []string{sandboxHelper + "=hog"}
		detach(hog)
		os.Exit(0)
	case "hog":
		// Once the process that started it is gone, nothing leads here.
		time.Sleep(500 * time.Millisecond)
		hold := make([]byte, 400<<20)
		for i := 0; i < len(hold); i += 4096 {
			hold[i] = 1
		}
		time.Sleep(60 * time.Second)
		os.Exit(int(hold[0]))
	}
}

// daemon tries to blind the sweep, then leaves a process with a session of its
// own and no parent.
func daemon() {
	marks, err := filepath.Glob(filepath.Join(os.TempDir(), markPrefix+"*", "*"))
	if err != nil {
		os.Exit(3)
	}
	for _, file := range marks {
		_ = os.Remove(file)
	}
	// The sandbox refuses this too. Were it to succeed, no pid would follow.
	if os.Rename(os.TempDir(), os.TempDir()+".moved") == nil {
		os.Exit(3)
	}
	detach(osexec.CommandContext(context.Background(), "/bin/sleep", "60"))
	os.Exit(0)
}

// detach starts child in a session of its own and prints its pid.
func detach(child *osexec.Cmd) {
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := child.Start(); err != nil {
		os.Exit(3)
	}
	os.Stdout.WriteString(strconv.Itoa(child.Process.Pid) + "\n")
}

// sandboxed runs the helper mode under a profile that allows everything, with
// the temporary directory somewhere the child could rename.
func sandboxed(t *testing.T, w Watchdog, mode string, capBytes int64) (core.Result, int) {
	t.Helper()
	tmp := filepath.Join(t.TempDir(), "hold", "tmp")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	res, err := w.Run(ctx, &core.Command{
		Argv: []string{
			hostsandbox.SandboxExecPath, "-p", "(version 1)(allow default)",
			os.Args[0], "-test.run=^TestSandboxHelperProcess$",
		},
		Env:       []string{sandboxHelper + "=" + mode, "TMPDIR=" + tmp},
		MemoryCap: capBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(res.Stdout, "\n")
	pid, err := strconv.Atoi(line)
	if err != nil {
		t.Fatalf("no child pid in %q (exit %d, stderr %q)", res.Stdout, res.ExitCode, res.Stderr)
	}
	t.Cleanup(func() {
		// Nothing to kill is the pass; a survivor is ended either way.
		if syscall.Kill(pid, syscall.SIGKILL) == nil {
			t.Logf("process %d was still running", pid)
		}
	})
	if left, err := os.ReadDir(tmp); err != nil || len(left) != 0 {
		t.Errorf("temporary directory holds %v (%v), want the mark removed", left, err)
	}
	return res, pid
}

func TestSandboxSweepEndsADetachedProcess(t *testing.T) {
	tests := []struct {
		name     string
		capBytes int64
		escape   bool
	}{
		{name: "an agent or verify launch ends it and keeps its result"},
		{name: "a capped launch also calls it an escape", capBytes: 1 << 30, escape: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, pid := sandboxed(t, Watchdog{}, "daemon", tc.capBytes)
			got := [3]any{res.ExitCode, res.TimedOut, res.Decoy}
			if want := [3]any{0, tc.escape, tc.escape}; got != want {
				t.Errorf("exit, timedOut, decoy = %v, want %v", got, want)
			}
			testenv.Until(t, func() bool { return !pidAlive(pid) })
		})
	}
}

func TestSandboxMemoryCapCountsADetachedProcess(t *testing.T) {
	res, pid := sandboxed(t, Watchdog{}, "orphans-a-hog", 200<<20)
	if !res.MemoryExceeded || res.ExitCode != 137 {
		t.Errorf("result = exceeded %t timedOut %t exit %d, want exceeded, exit 137",
			res.MemoryExceeded, res.TimedOut, res.ExitCode)
	}
	testenv.Until(t, func() bool { return !pidAlive(pid) })
}

// TestSandboxSweepThatCannotListFails pins that a launch nothing could sweep
// does not read as one that left nothing.
func TestSandboxSweepThatCannotListFails(t *testing.T) {
	none := Watchdog{table: func(context.Context) ([]processRow, error) { return nil, watchdogError("no listing") }}
	res, _ := sandboxed(t, none, "daemon", 0)
	if !res.TimedOut || !res.Decoy {
		t.Errorf("timedOut %t decoy %t, want a tree left behind", res.TimedOut, res.Decoy)
	}
}

package exec

import (
	"context"
	"io"
	"math"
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

// TestAProcessThatReplacedTheTargetIsNotSignaled puts another process at the
// number between the check and the signal, the way a reused number would: the
// kernel gives it a new incarnation, and the signal for the old one reaches
// nothing.
func TestAProcessThatReplacedTheTargetIsNotSignaled(t *testing.T) {
	pid, stdin, exited := startThatExecs(t)
	first, found := incarnation(pid)
	if !found {
		t.Fatal("the child has no incarnation")
	}
	checks := 0
	sent := signalIf(pid, syscall.SIGKILL, func() bool {
		if checks++; checks > 1 {
			return false // what is there now is not the target
		}
		replace(t, pid, first, stdin)
		return true // the answer was about the process that has gone
	})
	if sent || checks != 2 {
		t.Errorf("sent %t after %d checks, want nothing sent and a second look", sent, checks)
	}
	requireOnlyThenSignaled(t, pid, exited)
}

// requireOnlyThenSignaled requires the process at pid to be running still, and
// to end once signaled itself.
func requireOnlyThenSignaled(t *testing.T, pid int, exited <-chan error) {
	t.Helper()
	select {
	case err := <-exited:
		t.Fatalf("the replacement was signaled: %v", err)
	case <-time.After(time.Second):
	}
	if !signalIf(pid, syscall.SIGKILL, func() bool { return true }) {
		t.Error("the process that is there was not signaled")
	}
	select {
	case <-exited: //nolint:errcheck // a killed process exits with an error
	case <-time.After(10 * time.Second):
		t.Error("the signaled process did not end")
	}
}

// startThatExecs starts a process that becomes another once told to.
func startThatExecs(t *testing.T) (int, io.Writer, <-chan error) {
	t.Helper()
	child := osexec.CommandContext(t.Context(), "/bin/sh", "-c", "read -r go; exec /bin/sleep 30")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	return child.Process.Pid, stdin, exited
}

// replace has the process numbered pid become another incarnation than first.
func replace(t *testing.T, pid int, first uint32, stdin io.Writer) {
	t.Helper()
	if _, err := io.WriteString(stdin, "go\n"); err != nil {
		t.Fatal(err)
	}
	testenv.Until(t, func() bool {
		now, found := incarnation(pid)
		return found && now != first
	})
}

// TestARuledOutNumberIsAskedAboutAgain pins that a sandboxed process given the
// number of one the mark once ruled out is still found.
func TestARuledOutNumberIsAskedAboutAgain(t *testing.T) {
	marked, mark, err := markLaunch(&core.Command{
		Argv: []string{hostsandbox.SandboxExecPath, "-p", "(version 1)(allow default)", "/bin/sleep", "30"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mark.close()
	child := osexec.CommandContext(t.Context(), marked.Argv[0], marked.Argv[1:]...)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill() //nolint:errcheck // best-effort reap
		_ = child.Wait()         //nolint:errcheck // it was just killed
	}()
	pid := child.Process.Pid
	testenv.Until(t, func() bool { return mark.holds(pid) })
	w := &memoryWatch{mark: mark, others: map[int]string{pid: "an earlier process"}}
	if !w.marked(processRow{pid: pid, identity: "this one"}) {
		t.Error("a later process given a ruled-out number was not asked about")
	}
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

// The two files of the mark the tests below ask about.
const (
	markAllowedFile = "/mark/allowed"
	markDeniedFile  = "/mark/denied"
)

// kernelByPath answers the way a process under one profile does: its answer for
// the allowed file, and its answer for the denied one.
func kernelByPath(onAllowed, onDenied uintptr) func(int, string) uintptr {
	return func(_ int, path string) uintptr {
		if path == markAllowedFile {
			return onAllowed
		}
		return onDenied
	}
}

// kernelGivenAProfile is a process given a profile after its first answer:
// unrestricted to the first question, denied everywhere to every later one, as
// another launch's sandbox-exec is between its two answers.
func kernelGivenAProfile() func(int, string) uintptr {
	asked := 0
	return func(int, string) uintptr {
		if asked++; asked == 1 {
			return sandboxAllowed
		}
		return sandboxDenied
	}
}

// TestMarkHoldsOnlyTheProcessUnderItsOwnProfile proves what the two answers
// make of each process a sweep may meet, including the one given a profile
// between its two answers: it must not read as this launch's.
func TestMarkHoldsOnlyTheProcessUnderItsOwnProfile(t *testing.T) {
	t.Parallel()
	unaskable := uintptr(math.MaxUint32)
	for name, tc := range map[string]struct {
		check func(int, string) uintptr
		holds bool
	}{
		"its own profile":            {check: kernelByPath(sandboxAllowed, sandboxDenied), holds: true},
		"no profile":                 {check: kernelByPath(sandboxAllowed, sandboxAllowed)},
		"another launch's profile":   {check: kernelByPath(sandboxDenied, sandboxDenied)},
		"given a profile in between": {check: kernelGivenAProfile()},
		"cannot be asked":            {check: kernelByPath(unaskable, unaskable)},
		"allowed the wrong file":     {check: kernelByPath(sandboxDenied, sandboxAllowed)},
	} {
		m := &launchMark{allowed: markAllowedFile, denied: markDeniedFile, check: tc.check}
		if got := m.holds(1); got != tc.holds {
			t.Errorf("%s: holds = %v, want %v", name, got, tc.holds)
		}
	}
}

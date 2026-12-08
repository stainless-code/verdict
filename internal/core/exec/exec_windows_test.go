//go:build windows

package exec

import (
	"context"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// processQueryLimitedInformation is the least access that answers questions
// about a process.
const processQueryLimitedInformation = 0x1000

// TestExecuteTimeoutKillsTree proves the budget expiry kills the whole tree:
// a grandchild that ignores TERM is dead once Run returns the timeout code.
func TestExecuteTimeoutKillsTree(t *testing.T) {
	pidFile := filepath.ToSlash(filepath.Join(t.TempDir(), "grandchild.pid"))
	vcmd := `trap '' TERM; (trap '' TERM; exec sleep 30) & ` + pidReport(pidFile) + `; exec sleep 30`
	tctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	res, err := Watchdog{}.Run(tctx, &core.Command{Argv: []string{"bash", "-c", vcmd}, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != sigkillExit || !res.TimedOut || res.Decoy {
		t.Errorf("result = exit %d timedOut %v decoy %v; want exit %d, timedOut true, decoy false",
			res.ExitCode, res.TimedOut, res.Decoy, sigkillExit)
	}
	assertPidDead(t, pidFile)
}

// TestSpawnedChildIsInJobBeforeItRuns proves the job assignment lands before
// the suspended primary thread is resumed: a grandchild spawned at start is
// already inside the job, and the child is running afterwards.
func TestSpawnedChildIsInJobBeforeItRuns(t *testing.T) {
	child, err := spawnWatched(t.Context(), &core.Command{
		Argv: []string{"bash", "-c", "exec sleep 30"}, Env: os.Environ(),
	}, &canceller{})
	if err != nil {
		t.Fatal(err)
	}
	proc := child.proc
	defer reapWatched(t, proc)
	tr := treeFor(proc)
	if tr == nil {
		t.Fatal("no job registered for the spawned command")
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid32(proc.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer closeHandle(h)
	var inJob int32
	r, _, callErr := syscall.NewLazyDLL("kernel32.dll").NewProc("IsProcessInJob").Call(
		uintptr(h), uintptr(tr.handle), uintptr(unsafe.Pointer(&inJob)))
	if r == 0 {
		t.Fatalf("IsProcessInJob: %v", callErr)
	}
	if inJob == 0 {
		t.Error("child is not in its job object right after Start; a grandchild spawned now would escape the kill")
	}
	if !pidAlive(proc.Process.Pid) {
		t.Error("child is not running after spawnWatched: it was left suspended")
	}
}

// TestCancelKillsGrandchildSpawnedAtStart proves a canceled run is not read
// as a timeout and still kills the grandchild the child spawned immediately.
func TestCancelKillsGrandchildSpawnedAtStart(t *testing.T) {
	pidFile := filepath.ToSlash(filepath.Join(t.TempDir(), "grandchild.pid"))
	vcmd := `(exec sleep 30) & ` + pidReport(pidFile) + `; exec sleep 30`
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct {
		err error
		res core.Result
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := Watchdog{}.Run(ctx, &core.Command{Argv: []string{"bash", "-c", vcmd}, Env: os.Environ()})
		done <- outcome{err: err, res: res}
	}()
	readPid(t, pidFile)
	cancel()
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatal(o.err)
		}
		if o.res.TimedOut {
			t.Errorf("a cancel read as a timeout: %+v", o.res)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after the cancel")
	}
	assertPidDead(t, pidFile)
}

// TestLaunchRefusesWhenTheJobObjectCannotBeCreated proves a launch with no
// job object refuses for both commanders instead of running a tree a cancel
// could not end: the child never runs.
func TestLaunchRefusesWhenTheJobObjectCannotBeCreated(t *testing.T) {
	marker := filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	orig := createJobObject
	createJobObject = func() (syscall.Handle, error) { return 0, watchdogError("job object refused by the test") }
	t.Cleanup(func() { createJobObject = orig })
	for _, tc := range []struct {
		commander core.Commander
		name      string
	}{
		{name: "watchdog", commander: Watchdog{}},
		{name: "runner", commander: Runner{}},
	} {
		t.Run(tc.name, func(t *testing.T) { assertJoblessRefusal(t, tc.commander, marker) })
	}
}

func assertJoblessRefusal(t *testing.T, commander core.Commander, marker string) {
	t.Helper()
	vcmd := `: > '` + marker + `'`
	if _, err := commander.Run(t.Context(), &core.Command{
		Argv: []string{"bash", "-c", vcmd}, Env: os.Environ(),
	}); err == nil {
		t.Error("Run = nil error, want a refusal when the job object cannot be created")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("child ran without a job object: marker stat = %v", err)
	}
}

// TestEmptyJobHasNoSurvivor proves a job whose processes have all exited is not
// signalable, so a deadline that lands while Wait still drains is not recorded
// as an orphan kill.
func TestEmptyJobHasNoSurvivor(t *testing.T) {
	child, err := spawnWatched(t.Context(), &core.Command{
		Argv: []string{"bash", "-c", "exit 0"}, Env: os.Environ(),
	}, &canceller{})
	if err != nil {
		t.Fatal(err)
	}
	proc := child.proc
	defer releaseTree(proc)
	if err := proc.Wait(); err != nil {
		t.Fatal(err)
	}
	testenv.Until(t, func() bool { return !treeSignalable(proc) })
}

// TestLeaderWithAnExitCodeReadsAsExited proves a leader that has published its
// exit code counts as exited at once, although its object signals later: a
// cancel in between would otherwise claim a tree whose leader no kill changes.
func TestLeaderWithAnExitCodeReadsAsExited(t *testing.T) {
	for range 20 {
		proc := startLeader(t, "exit 0")
		spinWhileAlive(t, proc.Process.Pid)
		if !leaderExited(proc.Process) {
			t.Fatal("a leader with an exit code reads as running")
		}
		if err := collect(t, proc); err != nil {
			t.Fatal(err)
		}
	}
}

// spinWhileAlive returns as close behind pid's exit code as a caller can look,
// which a polling interval would miss.
func spinWhileAlive(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); pidAlive(pid); {
		if time.Now().After(deadline) {
			t.Fatal("the process never exited")
		}
	}
}

// TestJobAssignmentFailureNamesTheWin32Code proves a refused assignment is the
// typed job error a refused creation is, so its hint names the cause.
func TestJobAssignmentFailureNamesTheWin32Code(t *testing.T) {
	proc := startLeader(t, "exit 0")
	err := (&tree{handle: syscall.InvalidHandle}).attach(proc)
	jobErr, ok := errors.AsType[*core.JobObjectError](err)
	if !ok || jobErr.Errno == 0 {
		t.Errorf("attach = %#v, want a *core.JobObjectError with a Win32 code", err)
	}
	if err := collect(t, proc); err != nil {
		t.Fatal(err)
	}
}

// TestResumeOKReadsTheDWORD proves ResumeThread's verdict comes from the low
// 32 bits: a failure whose upper half carries junk still reads as a failure,
// not as a resumed thread that lets armStarted return success.
func TestResumeOKReadsTheDWORD(t *testing.T) {
	for _, tc := range []struct {
		name string
		word uintptr
		want bool
	}{
		{name: "failure", word: 0x00000000FFFFFFFF, want: false},
		{name: "failure with junk upper bits", word: 0xDEADBEEFFFFFFFFF, want: false},
		{name: "previous suspend count zero", word: 0, want: true},
		{name: "previous suspend count one", word: 1, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resumeOK(tc.word); got != tc.want {
				t.Errorf("resumeOK(%#x) = %v; want %v", tc.word, got, tc.want)
			}
		})
	}
}

// TestWin32OKReadsTheBOOL proves a BOOL result's verdict is its low 32 bits:
// FALSE with junk above it is still FALSE.
func TestWin32OKReadsTheBOOL(t *testing.T) {
	for _, tc := range []struct {
		name string
		word uintptr
		want bool
	}{
		{name: "false", word: 0, want: false},
		{name: "false with junk upper bits", word: 0xDEADBEEF00000000, want: false},
		{name: "true", word: 1, want: true},
		{name: "true with junk upper bits", word: 0xDEADBEEF00000001, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := win32OK(tc.word); got != tc.want {
				t.Errorf("win32OK(%#x) = %v; want %v", tc.word, got, tc.want)
			}
		})
	}
}

func pidReport(file string) string {
	return `cat /proc/$!/winpid > '` + file + `'`
}

// leaderReport writes the shell's own process id.
func leaderReport(file string) string {
	return `cat /proc/$$/winpid > '` + file + `'`
}

// reapWatched kills the spawned tree, reaps the child, and releases the job
// handle. Cleanup failures are logged, never failed here: the test's
// assertions own the verdict.
func reapWatched(t *testing.T, proc *osexec.Cmd) {
	t.Helper()
	if err := killGroup(proc); err != nil {
		t.Logf("kill spawned child: %v", err)
	}
	if err := proc.Wait(); err != nil {
		t.Logf("wait spawned child: %v", err)
	}
	releaseTree(proc)
}

// unreaped reports that pid's process object is signaled, which the caller's
// uncollected handle keeps open to ask. The exit code alone can be readable
// before the object signals.
func unreaped(t *testing.T, pid int) bool {
	t.Helper()
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, pid32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer closeHandle(h)
	event, err := syscall.WaitForSingleObject(h, 0)
	return err == nil && event == syscall.WAIT_OBJECT_0
}

func pidAlive(pid int) bool {
	const stillActive = 259
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, pid32(pid))
	if err != nil {
		return false
	}
	defer closeHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

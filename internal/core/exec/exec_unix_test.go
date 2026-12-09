//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package exec

import (
	"context"
	"errors"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

func pidReport(file string) string {
	return `echo $! > '` + file + `'`
}

// leaderReport writes the shell's own process id.
func leaderReport(file string) string {
	return `echo $$ > '` + file + `'`
}

func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// TestWatchdogRun proves the watchdog contract: argv runs, combined streams
// come back in Stdout, the wait code maps, and a clean run is not a timeout.
func TestWatchdogRun(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	res, err := Watchdog{}.Run(tctx, &core.Command{
		Argv: []string{"bash", "-c", `printf out; printf err >&2`},
		Env:  []string{"PATH=/bin:/usr/bin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "outerr" || res.Stderr != "" {
		t.Errorf("result = %+v, want combined outerr", res)
	}
	if res.ExitCode != 0 || res.TimedOut || res.Decoy {
		t.Errorf("result = %+v, want clean exit 0", res)
	}
}

// TestWatchdogExitCode proves nonzero exits come back as results, not
// errors.
func TestWatchdogExitCode(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	res, err := Watchdog{}.Run(tctx, &core.Command{Argv: []string{"bash", "-c", `exit 3`}})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 3 || res.TimedOut {
		t.Errorf("result = %+v, want exit 3", res)
	}
}

// TestWatchdogCapsCombinedOutput proves a child that writes past the
// combined cap is truncated to the documented tail, with the marker.
func TestWatchdogCapsCombinedOutput(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const limit = 4096
	res, err := Watchdog{}.Run(tctx, &core.Command{
		Argv:      []string{"bash", "-c", "yes | head -c 4194304"},
		OutputCap: limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.StdoutTruncated {
		t.Fatal("StdoutTruncated = false, want true")
	}
	if len(res.Stdout) > limit+len(truncationNotice(captureTail, limit)) {
		t.Errorf("Stdout = %d bytes, want <= cap plus the marker", len(res.Stdout))
	}
	if !strings.Contains(res.Stdout, "truncated") {
		t.Errorf("Stdout carries no truncation marker: %q", res.Stdout)
	}
}

// TestWatchdogNoisyChildStaysBounded pins the OOM vector: `yes` as a
// verifyCmd runs until the watchdog kills it, and the capture holds at most
// the cap instead of growing with the child.
func TestWatchdogNoisyChildStaysBounded(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	const limit = 4096
	res, err := Watchdog{}.Run(tctx, &core.Command{Argv: []string{"yes"}, OutputCap: limit})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut {
		t.Error("TimedOut = false, want true (the watchdog budget fired)")
	}
	if !res.StdoutTruncated {
		t.Fatal("StdoutTruncated = false, want true")
	}
	if len(res.Stdout) > limit+len(truncationNotice(captureTail, limit)) {
		t.Errorf("Stdout = %d bytes, want <= cap plus the marker", len(res.Stdout))
	}
}

// TestRunnerExit3IsData pins the GO-EXEC-05 rule: a completed process with a
// non-zero exit comes back as a result, never as a Go error.
func TestRunnerExit3IsData(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	res, err := Runner{}.Run(tctx, &core.Command{Argv: []string{"bash", "-c", `exit 3`}})
	if err != nil {
		t.Fatalf("err = %v, want a completed result", err)
	}
	if res.ExitCode != 3 {
		t.Errorf("ExitCode = %d, want 3", res.ExitCode)
	}
}

// TestRunnerStreamsStaySeparate proves the runner keeps stdout and stderr
// apart: fetch parses stdout as a document while probe stderr stages beside
// the bundle.
func TestRunnerStreamsStaySeparate(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	res, err := Runner{}.Run(tctx, &core.Command{Argv: []string{"bash", "-c", `printf out; printf err >&2`}})
	if err != nil {
		t.Fatalf("err = %v, want a completed result", err)
	}
	if res.Stdout != "out" || res.Stderr != "err" {
		t.Errorf("result = %+v, want stdout out and stderr err", res)
	}
}

// TestBothRunnersPassExtraFiles pins descriptor 3 for each: a held sandbox
// launch reports and waits on descriptors it inherits.
func TestBothRunnersPassExtraFiles(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	for name, cmdr := range map[string]core.Commander{"runner": Runner{}, "watchdog": Watchdog{}} {
		t.Run(name, func(t *testing.T) { assertExtraFile(tctx, t, cmdr) })
	}
}

func assertExtraFile(ctx context.Context, t *testing.T, cmdr core.Commander) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report")
	report, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = report.Close() }()
	res, err := cmdr.Run(ctx, &core.Command{
		Argv: []string{"bash", "-c", `printf ran >&3`}, ExtraFiles: []*os.File{report}, OutputCap: 1024,
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "ran" {
		t.Errorf("descriptor 3 got %q, %v", got, err)
	}
}

// TestRunnerStdin documents the one stdin quirk: a command that carries
// a reader uses it (post's payload), and a nil command reader falls back to
// the runner's Stdin, which itself defaults to inheriting this process's.
func TestRunnerStdin(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	t.Run("command stdin", func(t *testing.T) {
		assertRunnerStdout(tctx, t, Runner{}, &core.Command{
			Argv:  []string{"bash", "-c", `cat`},
			Stdin: strings.NewReader("from the command"),
		}, "from the command")
	})
	t.Run("runner stdin default", func(t *testing.T) {
		assertRunnerStdout(tctx, t, Runner{Stdin: strings.NewReader("from the runner")},
			&core.Command{Argv: []string{"bash", "-c", `cat`}}, "from the runner")
	})
}

// TestRunnerMissingTool proves the MissingTool pre-check is opt-in: with it
// the frozen core.MissingToolError drives the `missing: <tool>` line, and
// without it the spawn failure surfaces as a plain error.
func TestRunnerMissingTool(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	t.Run("pre-check on", func(t *testing.T) {
		_, err := Runner{MissingTool: true}.Run(tctx,
			&core.Command{Argv: []string{"verdict-no-such-tool"}})
		missing, ok := errors.AsType[*core.MissingToolError](err)
		if !ok || missing.Tool != "verdict-no-such-tool" {
			t.Fatalf("err = %v, want MissingToolError for the tool", err)
		}
	})
	t.Run("pre-check off", func(t *testing.T) {
		_, err := Runner{}.Run(tctx, &core.Command{Argv: []string{"verdict-no-such-tool"}})
		if err == nil {
			t.Fatal("err = nil, want a spawn error")
		}
		if _, ok := errors.AsType[*core.MissingToolError](err); ok {
			t.Fatalf("err = %v, want a spawn error, not MissingToolError", err)
		}
	})
}

func assertRunnerStdout(ctx context.Context, t *testing.T, runner Runner, cmd *core.Command, want string) {
	t.Helper()
	res, err := runner.Run(ctx, cmd)
	if err != nil {
		t.Fatalf("err = %v, want a completed result", err)
	}
	if res.Stdout != want {
		t.Errorf("Stdout = %q, want %q", res.Stdout, want)
	}
}

// TestRunnerCapsStdout proves an over-cap read refuses instead of returning
// a truncated document as success, and that the runner's cap is the default
// for commands that carry none.
func TestRunnerCapsStdout(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const limit = 32
	t.Run("command cap", func(t *testing.T) {
		res, err := Runner{}.Run(tctx, &core.Command{
			Argv:      []string{"bash", "-c", "head -c 4096 /dev/zero"},
			OutputCap: limit,
		})
		assertOutputCapped(t, res, err, limit, 4096)
	})
	t.Run("runner cap", func(t *testing.T) {
		res, err := Runner{OutputCap: limit}.Run(tctx,
			&core.Command{Argv: []string{"bash", "-c", "head -c 4096 /dev/zero"}})
		assertOutputCapped(t, res, err, limit, 4096)
	})
}

func assertOutputCapped(t *testing.T, res core.Result, err error, limit, delivered int) {
	t.Helper()
	capErr, ok := errors.AsType[*core.OutputCappedError](err)
	if !ok || capErr.Stream != "stdout" {
		t.Fatalf("err = %v, want OutputCappedError for stdout", err)
	}
	if capErr.Limit != limit {
		t.Errorf("cap = %d, want %d", capErr.Limit, limit)
	}
	if capErr.ReadBytes != delivered {
		t.Errorf("ReadBytes = %d, want the %d bytes the child wrote", capErr.ReadBytes, delivered)
	}
	if !res.StdoutTruncated {
		t.Error("StdoutTruncated = false, want true")
	}
	if len(res.Stdout) > limit+len(truncationNotice(captureHead, limit)) {
		t.Errorf("Stdout = %d bytes, want <= cap plus the marker", len(res.Stdout))
	}
}

// TestRunnerKeepsTwentyMiBDiff proves the fetch cap leaves the documented
// 20 MiB diff intact, so the existing cap/chunk decision still sees the
// whole payload.
func TestRunnerKeepsTwentyMiBDiff(t *testing.T) {
	const diffBytes = 20 << 20
	tctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	res, err := Runner{OutputCap: FetchOutputCap, MissingTool: true}.Run(tctx, &core.Command{
		Argv: []string{"bash", "-c", "head -c 20971520 /dev/zero"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.StdoutTruncated {
		t.Fatal("StdoutTruncated = true, want false at 20 MiB")
	}
	if len(res.Stdout) != diffBytes {
		t.Errorf("Stdout = %d bytes, want %d", len(res.Stdout), diffBytes)
	}
}

const holdSeconds = "9"

const returnBound = 6 * time.Second

// TestRunnerCancelDoesNotWaitForPipeHolders pins the Ctrl-C hang: the
// context ends, the child is killed, but a grandchild keeps the stdout pipe
// open. Run must give up on the pipe after WaitDelay instead of blocking
// until the grandchild exits (found by running `verdict fetch` against a gh
// that spawned a long-lived helper: SIGINT took 18s to exit 3). The context
// ends only once the child has reported its helper, because a deadline that
// runs from the call is spent by a machine that starts the child late, and a
// context that ended before the start refuses the spawn instead of killing a
// running child.
func TestRunnerCancelDoesNotWaitForPipeHolders(t *testing.T) {
	tctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pidFile := filepath.ToSlash(filepath.Join(t.TempDir(), "holder.pid"))
	t.Cleanup(func() { killReportedPid(pidFile) })
	type outcome struct {
		err error
		res core.Result
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := Runner{}.Run(tctx, &core.Command{
			Argv: []string{"sh", "-c", `sleep ` + holdSeconds + ` & ` + pidReport(pidFile) + `; wait`},
		})
		done <- outcome{res: res, err: err}
	}()
	testenv.Until(t, func() bool { return pidFileComplete(pidFile) })
	canceledAt := time.Now()
	cancel()
	// Bounded like every other wait: a Run that never returns fails here,
	// instead of holding the test until the package timeout.
	var got outcome
	testenv.Until(t, func() bool {
		select {
		case got = <-done:
			return true
		default:
			return false
		}
	})
	elapsed := time.Since(canceledAt)
	if elapsed > returnBound {
		t.Fatalf("Run took %v after the context ended; want it to return within %v of the kill", elapsed, returnBound)
	}
	if got.err != nil {
		t.Errorf("err = %v, want a completed result for the killed child", got.err)
	}
	if got.res.ExitCode != 137 {
		t.Errorf("ExitCode = %d, want 137 (SIGKILL by the context)", got.res.ExitCode)
	}
}

// pidFileComplete reports whether the fixture child has finished writing its
// pid: the line ends with a newline, so a read between the write's bytes never
// passes for a short pid.
func pidFileComplete(pidFile string) bool {
	raw, err := os.ReadFile(pidFile)
	return err == nil && strings.HasSuffix(string(raw), "\n")
}

// TestRunnerExitZeroWithLingeringPipeHolder pins the other WaitDelay arm: a
// child that exits 0 while a background helper still holds stdout is a
// completed process, not a spawn failure. The captured output is returned
// and the exit code stays 0.
func TestRunnerExitZeroWithLingeringPipeHolder(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pidFile := filepath.ToSlash(filepath.Join(t.TempDir(), "holder.pid"))
	start := time.Now()
	res, err := Runner{}.Run(tctx, &core.Command{
		Argv: []string{"sh", "-c", `printf done; sleep ` + holdSeconds + ` & ` + pidReport(pidFile)},
	})
	elapsed := time.Since(start)
	t.Cleanup(func() { killReportedPid(pidFile) })
	if err != nil {
		t.Fatalf("err = %v, want a completed result (the child exited 0)", err)
	}
	if res.ExitCode != 0 || res.Stdout != "done" {
		t.Errorf("result = exit %d stdout %q, want exit 0 stdout done", res.ExitCode, res.Stdout)
	}
	if elapsed > returnBound {
		t.Errorf("Run took %v; want it to stop waiting for the pipe holder within %v", elapsed, returnBound)
	}
}

func killReportedPid(pidFile string) {
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	if pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw))); convErr == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL) //nolint:errcheck // best-effort reap; the helper may already be gone
	}
}

// reportedPid reads the pid one fixture child wrote, failing when the child
// never got far enough to write it.
func reportedPid(t *testing.T, pidFile string) int {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("fixture never reported a pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("pid file = %q: %v", raw, err)
	}
	return pid
}

// TestWatchdogGracePeriodLetsTheChildExitCleanly proves the opt-in shutdown:
// the group is asked to stop with SIGTERM, this child catches it, writes its
// marker and exits 0, and the watchdog still reports the run as timed out
// without ever escalating to SIGKILL.
func TestWatchdogGracePeriodLetsTheChildExitCleanly(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "terminated")
	tctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := Watchdog{}.Run(tctx, &core.Command{
		Argv: []string{"bash", "-c", `trap 'printf caught > '` + shellQuote(marker) + `'; exit 0' TERM; ` +
			`printf started; while :; do sleep 0.05; done`},
		GracePeriod: 2 * time.Second,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(marker); err != nil || string(raw) != "caught" {
		t.Fatalf("marker = %q, %v: the group never received SIGTERM", raw, err)
	}
	if !res.TimedOut || res.ExitCode != 0 {
		t.Fatalf("result = %+v, want the deadline with the child's own exit 0", res)
	}
	if elapsed >= 1500*time.Millisecond {
		t.Fatalf("Run took %v: the group exited inside its grace, so no escalation was due", elapsed)
	}
}

// TestWatchdogGracePeriodEscalatesToSigkill proves a group that ignores SIGTERM
// is killed at the end of the grace period, grandchildren included.
func TestWatchdogGracePeriodEscalatesToSigkill(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	tctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := Watchdog{}.Run(tctx, &core.Command{
		Argv: []string{"bash", "-c", `trap '' TERM; bash -c 'trap "" TERM; printf %s $$ > '` +
			shellQuote(pidFile) + `'; while :; do sleep 0.05; done' & wait`},
		GracePeriod: 200 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	pid := reportedPid(t, pidFile)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) }) //nolint:errcheck // best-effort reap after the assertion
	if !res.TimedOut || res.ExitCode != 137 {
		t.Fatalf("result = %+v, want the SIGKILL escalation reported as 137", res)
	}
	if elapsed < 300*time.Millisecond {
		t.Fatalf("Run took %v: the group was killed before its grace period ended", elapsed)
	}
	testenv.Until(t, func() bool { return !pidAlive(pid) })
}

// TestWatchdogCancelBeforeTheDeadlineIsNotATimeout proves a budgeted run the
// operator cancels well inside its budget ends without claiming the watchdog
// fired.
func TestWatchdogCancelBeforeTheDeadlineIsNotATimeout(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	done := make(chan core.Result, 1)
	go func() {
		res, err := Watchdog{}.Run(ctx, &core.Command{
			Argv:        []string{"bash", "-c", `printf started > '` + marker + `'; exec sleep 30`},
			Env:         os.Environ(),
			GracePeriod: 2 * time.Second,
		})
		if err != nil {
			res.ExitCode = -1
		}
		done <- res
	}()
	testenv.Until(t, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	cancel()
	select {
	case res := <-done:
		if res.TimedOut {
			t.Fatalf("result = %+v, want no timeout for an operator cancel inside the budget", res)
		}
	case <-time.After(returnBound):
		t.Fatalf("Run did not return within %v of the cancel", returnBound)
	}
}

// manualDeadline is a context that expires as a deadline does, at the moment
// the test closes it.
type manualDeadline chan struct{}

func (manualDeadline) Deadline() (time.Time, bool) { return time.Time{}, false }

func (d manualDeadline) Done() <-chan struct{} { return d }

func (d manualDeadline) Err() error {
	select {
	case <-d:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (manualDeadline) Value(any) any { return nil }

// heldDeadline is a manualDeadline whose expired Err waits for release. The
// Cancel hook reads Err before it looks at the leader, so the test holds the
// hook there while the leader exits.
type heldDeadline struct {
	manualDeadline
	asked   func()
	release <-chan struct{}
}

func (d heldDeadline) Err() error {
	err := d.manualDeadline.Err()
	if err != nil {
		d.asked()
		<-d.release
	}
	return err
}

type runOutcome struct {
	err error
	res core.Result
}

// startRun runs script through commander in the background, reading args as
// "$1" onward.
func startRun(ctx context.Context, commander core.Commander, stdin io.Reader,
	script string, args ...string,
) <-chan runOutcome {
	done := make(chan runOutcome, 1)
	go func() {
		res, err := commander.Run(ctx, &core.Command{
			Argv:  append([]string{"sh", "-c", script, "sh"}, args...),
			Env:   os.Environ(),
			Stdin: stdin,
		})
		done <- runOutcome{err: err, res: res}
	}()
	return done
}

// heldInput is a stdin that ends only when its channel closes. os/exec waits
// for the copy, so Wait cannot return before then.
type heldInput <-chan struct{}

func (h heldInput) Read([]byte) (int, error) {
	<-h
	return 0, io.EOF
}

// TestRunnerCancelAfterTheLeaderExitedEndsItsGroup proves a cancel that lands
// after the leader exited, while Run still waits, ends the descendant left in
// the leader's group and records no timeout.
func TestRunnerCancelAfterTheLeaderExitedEndsItsGroup(t *testing.T) {
	dir := t.TempDir()
	leaderFile := filepath.Join(dir, "leader.pid")
	survivorFile := filepath.Join(dir, "survivor.pid")
	t.Cleanup(func() { killReportedPid(survivorFile) })
	release := make(chan struct{})
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(letGo)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := startRun(ctx, Runner{}, heldInput(release),
		`(while :; do sleep 0.05; done) & echo $! > "$1"; echo $$ > "$2"`, survivorFile, leaderFile)
	leader := readPid(t, leaderFile)
	testenv.Until(t, func() bool { return overOrGone(t, leader) })
	if left := readPid(t, survivorFile); !pidAlive(left) {
		t.Fatalf("survivor %d is not running before the cancel", left)
	}
	cancel()
	letGo()
	res := awaitResult(t, done)
	if res.ExitCode != 0 || res.TimedOut {
		t.Errorf("result = exit %d timedOut %v; want the leader's exit 0 and no timeout", res.ExitCode, res.TimedOut)
	}
	assertPidDead(t, survivorFile)
}

func awaitResult(t *testing.T, done <-chan runOutcome) core.Result {
	t.Helper()
	var o runOutcome
	testenv.Until(t, func() bool {
		select {
		case o = <-done:
			return true
		default:
			return false
		}
	})
	if o.err != nil {
		t.Fatal(o.err)
	}
	return o.res
}

// psBound ends one ps(1) probe that stalls, so [testenv.Until] gets its turn
// to retry or to fail.
const psBound = 2 * time.Second

// procState is ps(1)'s state column for pid, a witness that is not the code
// under test. It is empty when ps lists nothing and when ps fails, so only a
// state it names proves anything.
func procState(t *testing.T, pid int) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), psBound)
	defer cancel()
	probe := osexec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid))
	probe.WaitDelay = psBound
	out, err := probe.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// unreaped reports that pid has exited and nothing has collected it.
func unreaped(t *testing.T, pid int) bool {
	t.Helper()
	return strings.HasPrefix(procState(t, pid), "Z")
}

// TestWatchdogLeaderThatExitsAtTheDeadlineIsNotATimeout drives the order
// os/exec allows: the deadline passes under a running leader, the leader exits
// on its own, and only then does the Cancel hook look. The run keeps the
// leader's exit and records no kill.
func TestWatchdogLeaderThatExitsAtTheDeadlineIsNotATimeout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "leader.pid")
	exitFile := filepath.Join(dir, "exit")
	asked := make(chan struct{})
	release := make(chan struct{})
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(func() { touch(t, exitFile); letGo() })
	ctx := heldDeadline{
		manualDeadline: make(manualDeadline),
		asked:          sync.OnceFunc(func() { close(asked) }),
		release:        release,
	}
	done := startRun(ctx, Watchdog{}, nil,
		`echo $$ > "$1"; while [ ! -e "$2" ]; do sleep 0.05; done; exit 3`, pidFile, exitFile)
	leader := readPid(t, pidFile)
	close(ctx.manualDeadline)
	testenv.Until(t, func() bool {
		select {
		case <-asked:
			return true
		default:
			return false
		}
	})
	touch(t, exitFile)
	testenv.Until(t, func() bool { return overOrGone(t, leader) })
	letGo()
	res := awaitResult(t, done)
	if res.ExitCode != 3 || res.TimedOut || res.Decoy {
		t.Errorf("result = exit %d timedOut %v decoy %v; want exit 3, timedOut false, decoy false",
			res.ExitCode, res.TimedOut, res.Decoy)
	}
}

// TestCancelHookClaimsAStoppedLeader proves a stopped child still counts as
// running when its budget ends, though macOS reports it to a waitid that asked
// for exits alone.
func TestCancelHookClaimsAStoppedLeader(t *testing.T) {
	proc := startLeader(t, `kill -STOP $$`)
	t.Cleanup(func() { _ = killGroup(proc) }) //nolint:errcheck // best-effort reap; the hook normally killed it
	testenv.Until(t, func() bool { return strings.HasPrefix(procState(t, proc.Process.Pid), "T") })
	expired, err := hookAtDeadline(t, cancelHook, proc)
	if err != nil || !expired {
		t.Fatalf("hook = %v, expired %v; want the stopped leader killed as timed out", err, expired)
	}
	exitErr, ok := errors.AsType[*osexec.ExitError](collect(t, proc))
	if !ok {
		t.Fatal("the stopped leader exited cleanly, want it killed")
	}
	if status, ok := waitStatusOf(exitErr); !ok || status.signal != int(syscall.SIGKILL) {
		t.Errorf("wait status = %+v, want SIGKILL", status)
	}
}

// TestWatchdogDeadlineAfterTheLeaderExitedIsNotAKill proves the budget claims
// only a child that is still running: the leader exits, a descendant holds the
// output open, and the deadline passes during that wait. The run reads as the
// leader's own exit with its survivor swept, not as a watchdog kill.
func TestWatchdogDeadlineAfterTheLeaderExitedIsNotAKill(t *testing.T) {
	dir := t.TempDir()
	leaderFile := filepath.Join(dir, "leader.pid")
	holderFile := filepath.Join(dir, "holder.pid")
	t.Cleanup(func() { killReportedPid(holderFile) })
	ctx := make(manualDeadline)
	done := startRun(ctx, Watchdog{}, nil, `sleep 30 & echo $! > "$1"; echo $$ > "$2"`, holderFile, leaderFile)
	leader := readPid(t, leaderFile)
	testenv.Until(t, func() bool { return overOrGone(t, leader) })
	close(ctx)
	res := awaitResult(t, done)
	if res.ExitCode != 0 || !res.TimedOut || !res.Decoy {
		t.Errorf("result = exit %d timedOut %v decoy %v; want exit 0, timedOut true, decoy true",
			res.ExitCode, res.TimedOut, res.Decoy)
	}
	assertPidDead(t, holderFile)
}

// shellQuote wraps one fixture path in single quotes for the child's shell.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// TestRunnerBothStreamsPastCapDoNotDeadlock proves a child that floods stdout
// and stderr at once, both far past the cap and both larger than a pipe
// buffer, still finishes: the capture discards the surplus without ever
// pushing back on the child. Stdout keeps its head, stderr its tail.
func TestRunnerBothStreamsPastCapDoNotDeadlock(t *testing.T) {
	tctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const limit = 32
	script := `head -c 300000 /dev/zero | tr '\0' a >&2 & ` +
		`head -c 300000 /dev/zero | tr '\0' b; wait; printf END >&2`
	start := time.Now()
	res, err := Runner{OutputCap: limit}.Run(tctx, &core.Command{Argv: []string{"sh", "-c", script}})
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("Run took %v: a flooded pipe stalled the child", elapsed)
	}
	if _, ok := errors.AsType[*core.OutputCappedError](err); !ok {
		t.Fatalf("err = %v, want OutputCappedError for the over-cap stdout", err)
	}
	wantOut := strings.Repeat("b", limit) + truncationNotice(captureHead, limit)
	if res.Stdout != wantOut {
		t.Errorf("Stdout = %q, want the first %d bytes plus the notice", res.Stdout, limit)
	}
	wantErr := strings.Repeat("a", limit-len("END")) + "END" + truncationNotice(captureTail, limit)
	if res.Stderr != wantErr || !res.StderrTruncated {
		t.Errorf("Stderr = %q (truncated %v), want the last %d bytes plus the notice", res.Stderr, res.StderrTruncated, limit)
	}
}

// TestWatchdogOperatorCancelIsNotATimeout proves a cancel with no deadline
// stops the run promptly and does not read as a timeout, on both the watchdog
// and the runner.
func TestWatchdogOperatorCancelIsNotATimeout(t *testing.T) {
	for _, tc := range []struct {
		run  func(context.Context, *core.Command) (core.Result, error)
		name string
	}{
		{name: "watchdog", run: Watchdog{}.Run},
		{name: "runner", run: Runner{}.Run},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := runThenCancel(t, tc.run)
			if res.TimedOut {
				t.Errorf("TimedOut = true after an operator cancel, want false: %+v", res)
			}
		})
	}
}

// runThenCancel cancels a child once its marker file shows it is running, and
// returns the result, failing if Run does not return within returnBound.
func runThenCancel(t *testing.T, run func(context.Context, *core.Command) (core.Result, error)) core.Result {
	t.Helper()
	marker := filepath.Join(t.TempDir(), "started")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type outcome struct {
		err error
		res core.Result
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := run(ctx, &core.Command{
			Argv: []string{"bash", "-c", `echo started > '` + marker + `'; exec sleep 30`},
			Env:  os.Environ(),
		})
		done <- outcome{err: err, res: res}
	}()
	testenv.Until(t, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	cancel()
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatal(o.err)
		}
		return o.res
	case <-time.After(returnBound):
		t.Fatalf("Run did not return within %v of the cancel", returnBound)
	}
	return core.Result{}
}

// TestNewSessionHasNoTerminalAndDiesWithItsTree proves a NewSession launch
// leads a session of its own — no controlling terminal to push input into —
// and that the watchdog's group kill still reaches its whole tree: a
// grandchild sleeping past the budget dies with it, no orphan left.
func TestNewSessionHasNoTerminalAndDiesWithItsTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	tctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	// The PID file goes to the script as "$1", so a path with a space stays
	// one word.
	script := `sleep 30 & echo $! > "$1"; ps -o sess=,pgid= -p $$; ps -o tty= -p $$; wait`
	res, err := Watchdog{}.Run(tctx, &core.Command{
		Argv: []string{"/bin/sh", "-c", script, "sh", pidFile}, Env: os.Environ(), NewSession: true,
		GracePeriod: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut {
		t.Errorf("result = %+v, want the budget to fire", res)
	}
	lines := strings.Fields(res.Stdout)
	if len(lines) < 3 || lines[2] != "??" && lines[2] != "?" {
		t.Errorf("ps = %q, want a session with no controlling terminal", res.Stdout)
	}
	assertPidDead(t, pidFile)
}

// TestUncollectedLeaderIsNotItsOwnSurvivor proves a cancel that finds a leader
// exited and not yet collected, with nothing left behind, records no orphan:
// the leader alone still answers for its group until Wait takes it.
func TestUncollectedLeaderIsNotItsOwnSurvivor(t *testing.T) {
	skipUnlessUnreapedReads(t)
	proc := startLeader(t, "exit 0")
	testenv.Until(t, func() bool { return unreaped(t, proc.Process.Pid) })
	ctx := newFiredContext(context.DeadlineExceeded)
	ctx.fire()
	var owner canceller
	hook := owner.own(proc, 0, cancelHook(ctx, proc, 0, &owner.expired))
	done := make(chan error, 1)
	go func() { done <- proc.Wait() }()
	if err := hook(); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("hook = %v, want os.ErrProcessDone", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if owner.leftKilled.Load() {
		t.Error("an uncollected leader was recorded as a left-behind tree")
	}
}

package verifycore

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

// relaunchMarker is in the argv of the one command a [relaunchBwrap] shim
// meters, so the probes the sandbox runs for itself pass through unmetered.
const relaunchMarker = "verdict-relaunch-marker"

// bwrapMountRace is what bubblewrap prints when an entry the host removed
// between its look and its mount fails the launch.
const bwrapMountRace = "bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: " +
	"Unable to mount source on destination: No such file or directory"

// relaunchBwrap puts a `bwrap` first on PATH that ends the first failFirst
// launches of the metered command the way that race does, before anything
// starts, and runs the real one for every other. It returns the file counting
// the metered launches.
func relaunchBwrap(t *testing.T, failFirst int, message string) (launches string) {
	t.Helper()
	bwrapPath, err := exec.LookPath("bwrap")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	launches = filepath.Join(dir, "launches")
	shim := `#!/bin/sh
case " $* " in
*"` + relaunchMarker + `"*)
	n=0
	[ -f '` + launches + `' ] && read -r n < '` + launches + `'
	n=$((n+1))
	echo "$n" > '` + launches + `'
	if [ "$n" -le ` + strconv.Itoa(failFirst) + ` ]; then
		echo "` + message + `" >&2
		exit 1
	fi
	;;
esac
exec '` + bwrapPath + `' "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "bwrap"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return launches
}

func launchCount(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestBwrapMakesALaunchAgainThatEndedBeforeTheCommandStarted proves a launch
// bubblewrap failed on a mount, a command never started, is made again and the
// failure is not the command's output.
func TestBwrapMakesALaunchAgainThatEndedBeforeTheCommandStarted(t *testing.T) {
	requireBwrap(t)
	launches := relaunchBwrap(t, 1, bwrapMountRace)
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, "notes"), "notes")
	s := prepareSwapSandbox(t, home)
	ctx, cancel := probeContext()
	defer cancel()
	res, ref := runCommand(ctx, coreexec.Watchdog{}, `: `+relaunchMarker+`; cat "$HOME/notes"`, 60, s.root, s.env, s.sb)
	if ref != nil || res.ExitCode != 0 || res.Stdout != "notes" {
		t.Errorf("run = %q (exit %d), ref = %v; want the command's own output", res.Stdout, res.ExitCode, ref)
	}
	if got := launchCount(t, launches); got != 2 {
		t.Errorf("launches = %d, want 2: the failed one and the one made again", got)
	}
}

// TestBwrapGivesUpOnALaunchThatKeepsEndingBeforeTheCommandStarts proves the
// launches are bounded: a bubblewrap that cannot build the sandbox is not made
// again forever.
func TestBwrapGivesUpOnALaunchThatKeepsEndingBeforeTheCommandStarts(t *testing.T) {
	requireBwrap(t)
	launches := relaunchBwrap(t, 1000, bwrapMountRace)
	home := homeOutsideTmp(t)
	s := prepareSwapSandbox(t, home)
	ctx, cancel := probeContext()
	defer cancel()
	res, ref := runCommand(ctx, coreexec.Watchdog{}, `: `+relaunchMarker+`; true`, 60, s.root, s.env, s.sb)
	if ref != nil || res.ExitCode != 1 || !strings.Contains(res.Stdout, bwrapMountRace) {
		t.Errorf("run = %q (exit %d), ref = %v; want the last launch's own failure", res.Stdout, res.ExitCode, ref)
	}
	if got := launchCount(t, launches); got != 3 {
		t.Errorf("launches = %d, want 3", got)
	}
}

// TestBwrapDoesNotMakeALaunchAgainThatFailedForAnotherReason proves only a path
// that vanished is waited out: a bubblewrap that cannot build the sandbox at
// all fails the same way on the next try, and that failure stands at once.
func TestBwrapDoesNotMakeALaunchAgainThatFailedForAnotherReason(t *testing.T) {
	requireBwrap(t)
	const refusal = "bwrap: No permissions to creating new namespace"
	launches := relaunchBwrap(t, 1000, refusal)
	home := homeOutsideTmp(t)
	s := prepareSwapSandbox(t, home)
	ctx, cancel := probeContext()
	defer cancel()
	res, ref := runCommand(ctx, coreexec.Watchdog{}, `: `+relaunchMarker+`; true`, 60, s.root, s.env, s.sb)
	if ref != nil || res.ExitCode != 1 || !strings.Contains(res.Stdout, refusal) {
		t.Errorf("run = %q (exit %d), ref = %v; want the launch's own failure", res.Stdout, res.ExitCode, ref)
	}
	if got := launchCount(t, launches); got != 1 {
		t.Errorf("launches = %d, want 1", got)
	}
}

// TestBwrapDoesNotMakeACommandThatFailedAgain proves a command that started and
// exited non-zero ran once: only a launch that ran nothing is repeated. The
// command prints the very report a launch is made again for, so that it started
// is all that stops the second launch.
func TestBwrapDoesNotMakeACommandThatFailedAgain(t *testing.T) {
	requireBwrap(t)
	launches := relaunchBwrap(t, 0, bwrapMountRace)
	home := homeOutsideTmp(t)
	s := prepareSwapSandbox(t, home)
	ctx, cancel := probeContext()
	defer cancel()
	res, ref := runCommand(ctx, coreexec.Watchdog{}, `: `+relaunchMarker+`; echo "`+bwrapMountRace+`" >&2; exit 7`, 60, s.root, s.env, s.sb)
	if ref != nil || res.ExitCode != 7 || !strings.Contains(res.Stdout, bwrapMountRace) {
		t.Errorf("run = %q (exit %d), ref = %v; want exit 7 after the command's own report", res.Stdout, res.ExitCode, ref)
	}
	if got := launchCount(t, launches); got != 1 {
		t.Errorf("launches = %d, want 1", got)
	}
}

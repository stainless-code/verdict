package verifycore

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

const relaunchMarker = "verdict-relaunch-marker"

const bwrapMountRace = "bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: " +
	"Unable to mount source on destination: No such file or directory"

// bwrapMountTableRace is what bubblewrap prints where the entry goes between
// its mount and its look at the mount table.
const bwrapMountTableRace = `bwrap: Can't bind mount /oldroot/h/x on /newroot/h/x: ` +
	`Unable to find \"/newroot/h/x//deleted (deleted)\" in mount table`

// relaunchBwrap puts a bwrap on PATH whose first launches of a marked command
// run meanwhile, print message and end before the command starts.
func relaunchBwrap(t *testing.T, failFirst int, message, meanwhile string) (launches string) {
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
		` + meanwhile + `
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

func TestBwrapMakesALaunchAgainThatEndedBeforeTheCommandStarted(t *testing.T) {
	requireBwrap(t)
	t.Run("mount", func(t *testing.T) { checkPlannedAgain(t, bwrapMountRace) })
	t.Run("mount table", func(t *testing.T) { checkPlannedAgain(t, bwrapMountTableRace) })
}

// checkPlannedAgain has the first launch end with message once a new file is in
// the home, which only a new plan shows.
func checkPlannedAgain(t *testing.T, message string) {
	t.Helper()
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, "notes"), "notes")
	launches := relaunchBwrap(t, 1, message, `echo later > '`+home+`/later'`)
	s := prepareSwapSandbox(t, home)
	res, ref := s.runMarked(t, `cat "$HOME/notes" "$HOME/later"`)
	if ref != nil || res.ExitCode != 0 || res.Stdout != "noteslater\n" {
		t.Errorf("run = %q (exit %d), ref = %v; want both files", res.Stdout, res.ExitCode, ref)
	}
	if got := launchCount(t, launches); got != 2 {
		t.Errorf("launches = %d, want 2: the failed one and the one made again", got)
	}
}

// deadlines notes the time limit of every launch.
type deadlines struct {
	coreexec.Watchdog

	at []time.Time
}

func (d *deadlines) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	at, _ := ctx.Deadline()
	d.at = append(d.at, at)
	return d.Watchdog.Run(ctx, cmd)
}

func TestEachLaunchHasTheWholeTimeout(t *testing.T) {
	requireBwrap(t)
	relaunchBwrap(t, 2, bwrapMountRace, "")
	s := prepareSwapSandbox(t, homeOutsideTmp(t))
	var launched deadlines
	res, ref := runCommand(t.Context(), &launched, `: `+relaunchMarker+`; echo ran`, 60, s.root, s.env, s.sb)
	if ref != nil || res.Stdout != "ran\n" || len(launched.at) != 3 {
		t.Fatalf("run = %q, ref = %v, %d launches; want the third one to run it", res.Stdout, ref, len(launched.at))
	}
	if !launched.at[0].Before(launched.at[1]) || !launched.at[1].Before(launched.at[2]) {
		t.Errorf("the launches end at %v, want that the tries before one cost it no time", launched.at)
	}
}

// TestBwrapStartsWhileOtherProgramsChangeTheHome runs commands while folders
// come and go beside them, the way they do in a user's cache directory.
func TestBwrapStartsWhileOtherProgramsChangeTheHome(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, "notes"), "notes")
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		churn(home, stop)
	}()
	t.Cleanup(func() { close(stop); <-stopped })
	s := prepareSwapSandbox(t, home)
	for range 10 {
		if res, ref := s.runMarked(t, `cat "$HOME/notes"`); ref != nil || res.ExitCode != 0 || res.Stdout != "notes" {
			t.Fatalf("run = %q (exit %d), ref = %v; want the command's own output", res.Stdout, res.ExitCode, ref)
		}
	}
}

// churnPause leaves time for a try between two changes, as programs in a cache
// directory do. Without one, a try gets through only by luck.
const churnPause = 10 * time.Millisecond

func churn(dir string, stop <-chan struct{}) {
	for n := 0; ; n++ {
		select {
		case <-stop:
			return
		case <-time.After(churnPause):
			came := filepath.Join(dir, "came-"+strconv.Itoa(n%6))
			_ = os.Mkdir(came, 0o700) //nolint:errcheck // one that is still there is as good
			_ = os.Remove(filepath.Join(dir, "came-"+strconv.Itoa((n+3)%6)))
		}
	}
}

func (s swapSandbox) runMarked(t *testing.T, vcmd string) (core.Result, *core.RefusalError) {
	t.Helper()
	ctx, cancel := probeContext()
	defer cancel()
	return runCommand(ctx, coreexec.Watchdog{}, `: `+relaunchMarker+`; `+vcmd, 60, s.root, s.env, s.sb)
}

// TestBwrapHoldsALaterTryToTheFirstPlan swaps a path between two tries, so
// that the second plan alone would show the key: it lists the store as it is by
// then.
func TestBwrapHoldsALaterTryToTheFirstPlan(t *testing.T) {
	requireBwrap(t)
	for name, tc := range map[string]struct{ swap, read, named string }{
		"a key moved out of its store": {`mv "$H/.ssh/id" "$H/shown"`, `cat "$HOME/shown"`, "shown"},
		"a store moved":                {`mv "$H/.ssh" "$H/shown"`, `cat "$HOME/shown/id"`, "shown"},
		"a store relinked":             {`mv "$H/.ssh" "$H/work/was"; mkdir "$H/new"; ln -s new "$H/.ssh"`, `cat "$HOME/work/was/id"`, ".ssh"},
	} {
		t.Run(name, func(t *testing.T) {
			home := homeOutsideTmp(t)
			writeSandboxFile(t, filepath.Join(home, ".ssh", "id"), "KEY")
			writeSandboxFile(t, filepath.Join(home, "work", "notes"), "notes")
			launches := relaunchBwrap(t, 1, bwrapMountRace, `H='`+home+`'; `+tc.swap)
			s := prepareSwapSandbox(t, home)
			s.requireNothingRan(t, `: `+relaunchMarker+`; `+tc.read, filepath.Join(home, tc.named))
			if got := launchCount(t, launches); got != 2 {
				t.Errorf("launches = %d, want 2: a refusal that stands is not tried again", got)
			}
		})
	}
}

func TestBwrapGivesUpOnALaunchThatKeepsEndingBeforeTheCommandStarts(t *testing.T) {
	requireBwrap(t)
	launches := relaunchBwrap(t, 1000, bwrapMountRace, "")
	t.Cleanup(hostsandbox.TriesForTest(3))
	s := prepareSwapSandbox(t, homeOutsideTmp(t))
	s.requireNothingRan(t, `: `+relaunchMarker, "another program created, deleted or replaced \"/h/x\" while the sandbox "+
		"was being built, in each of 3 tries (this path in the last one); nothing ran: run it again once nothing is "+
		"changing the entries of \"/h\"")
	if got := launchCount(t, launches); got != 3 {
		t.Errorf("launches = %d, want 3", got)
	}
}

func TestBwrapDoesNotMakeALaunchAgainThatFailedForAnotherReason(t *testing.T) {
	requireBwrap(t)
	const refusal = "bwrap: No permissions to creating new namespace"
	launches := relaunchBwrap(t, 1000, refusal, "")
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

func TestBwrapDoesNotMakeACommandThatFailedAgain(t *testing.T) {
	requireBwrap(t)
	launches := relaunchBwrap(t, 0, bwrapMountRace, "")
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

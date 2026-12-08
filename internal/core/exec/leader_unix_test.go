//go:build linux || darwin

package exec

import (
	"context"
	"errors"
	"io"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestTheLeaderIsUncollectedWhenItsGroupIsSignaled has the process each group
// signal is for say what its leader is at that moment. A leader still waiting
// to be collected keeps the group id its own; a collected one reads as nothing,
// and the signal could then reach a stranger's group.
func TestTheLeaderIsUncollectedWhenItsGroupIsSignaled(t *testing.T) {
	// The survivor outlives its leader and asks on the signal that ends it.
	onSignal := `trap 'ps -o stat= -p "$0" > "$1"; exit 0' TERM; : > "$2"; while :; do sleep 0.05; done`
	// The orphan sweep sends only SIGKILL, so this one asks while the sweep
	// is waiting out its grace.
	duringSweep := `: > "$2"; sleep 1; ps -o stat= -p "$0" > "$1"; sleep 30`
	for _, tc := range []struct {
		commander core.Commander
		name      string
		survivor  string
		output    string
		cancel    bool
	}{
		{name: "watchdog cancel", commander: Watchdog{}, survivor: onSignal, cancel: true},
		{name: "runner cancel", commander: Runner{}, survivor: onSignal, cancel: true},
		{name: "watchdog orphan sweep", commander: Watchdog{}, survivor: duringSweep, output: ">/dev/null 2>&1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			state, ready, leader := filepath.Join(dir, "state"), filepath.Join(dir, "ready"), filepath.Join(dir, "leader")
			script := `sh -c "$1" $$ "$2" "$3" ` + tc.output + ` & ` + leaderReport(leader) +
				`; while [ ! -e "$3" ]; do sleep 0.01; done`
			ctx := newFiredContext(context.Canceled)
			done := runInBackground(ctx, tc.commander, &core.Command{
				Argv: []string{"sh", "-c", script, "sh", tc.survivor, state, ready}, GracePeriod: time.Second,
			})
			if tc.cancel {
				fireOnceOver(t, ctx, leader)
			}
			wantReturn(t, done)
			requireUncollected(t, state)
		})
	}
}

// fireOnceOver cancels once the process the file names is over.
func fireOnceOver(t *testing.T, ctx *firedContext, file string) {
	t.Helper()
	pid := readPid(t, file)
	testenv.Until(t, func() bool { return overOrGone(t, pid) })
	ctx.fire()
}

func runInBackground(ctx context.Context, commander core.Commander, cmd *core.Command) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := commander.Run(ctx, cmd)
		done <- err
	}()
	return done
}

func wantReturn(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("it did not return")
	}
}

// requireUncollected requires the state ps gave for the leader to be a
// zombie's.
func requireUncollected(t *testing.T, state string) {
	t.Helper()
	got, err := os.ReadFile(state)
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(got)), "Z") {
		t.Errorf("the leader read as %q (%v) when its group was signaled, want it exited and uncollected", got, err)
	}
}

// TestCollectWaitsForASignalInFlight is the race between a look at the leader
// and the group signal that follows it: the leader exits in between, and it
// must not be collected before the signal is sent.
func TestCollectWaitsForASignalInFlight(t *testing.T) {
	proc, leader, stdin := startHeld(t)
	owner := &canceller{proc: proc}
	// Held, as [canceller.halt] holds it from its look to its signal.
	owner.mu.Lock()
	release := sync.OnceFunc(owner.mu.Unlock)
	defer release()
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	collected := make(chan error, 1)
	go func() {
		leader.await()
		collected <- owner.collect(leader)
	}()
	testenv.Until(t, func() bool { return unreaped(t, proc.Process.Pid) })
	select {
	case err := <-collected:
		t.Fatalf("the leader was collected under a signal in flight (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	if !unreaped(t, proc.Process.Pid) {
		t.Fatal("the leader is gone while the signal is in flight")
	}
	release()
	wantReturn(t, collected)
}

// startHeld starts a held leader that exits when its standard input closes.
func startHeld(t *testing.T) (*osexec.Cmd, *heldLeader, io.Closer) {
	t.Helper()
	proc := osexec.CommandContext(t.Context(), "sh", "-c", "read -r go || :")
	if err := setGroup(proc, false); err != nil {
		t.Fatal(err)
	}
	stdin, err := proc.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	leader, err := holdLeader(proc)
	if err != nil {
		t.Fatal(err)
	}
	if err := startTree(proc); err != nil {
		t.Fatal(err)
	}
	leader.started()
	return proc, leader, stdin
}

// TestNoGroupSignalFollowsCollect pins that a hook os/exec calls late sends
// nothing to a number that may be another group's by then.
func TestNoGroupSignalFollowsCollect(t *testing.T) {
	proc, left := startWithSurvivor(t)
	testenv.Until(t, func() bool { return unreaped(t, proc.Process.Pid) })
	var owner canceller
	ctx := newFiredContext(context.Canceled)
	ctx.fire()
	hook := owner.own(proc, 0, runnerCancel(ctx, proc, 0, &owner.expired))
	exitErr, ok := errors.AsType[*osexec.ExitError](owner.collect(&heldLeader{proc: proc}))
	if !ok || exitErr.ExitCode() != survivorLeaderExit {
		t.Fatalf("collect = %v, want exit %d", exitErr, survivorLeaderExit)
	}
	if err := hook(); !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("hook = %v, want os.ErrProcessDone", err)
	}
	owner.halt()
	// The survivor answers only if nothing signaled it.
	touch(t, left.ask)
	testenv.Until(t, func() bool {
		_, err := os.Stat(left.answer)
		return err == nil
	})
}

package exec

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// shortRuns is how many short commands one timing measures, and shortRunsBound
// the time they may take together: a watchdog that notices each exit a second
// late needs at least twenty seconds, and process spawns alone need a fraction
// of the bound even on a loaded runner.
const (
	shortRuns      = 20
	shortRunsBound = 5 * time.Second
)

// hungKillBound is far under the hung child's sixty seconds, so only a kill
// returns inside it.
const hungKillBound = 20 * time.Second

// TestDeadlineDoesNotDelayAShortCommand proves a deadline costs a command
// nothing: both commanders return when the child exits, not at a later tick of
// their own.
func TestDeadlineDoesNotDelayAShortCommand(t *testing.T) {
	cmd := &core.Command{Argv: []string{"git", "--version"}, Env: testenv.Base(nil)}
	for _, tc := range []struct {
		commander core.Commander
		name      string
		budget    time.Duration
	}{
		{name: "watchdog without a deadline", commander: Watchdog{}},
		{name: "watchdog with a deadline", commander: Watchdog{}, budget: time.Minute},
		{name: "runner without a deadline", commander: Runner{}},
		{name: "runner with a deadline", commander: Runner{}, budget: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			elapsed := timeShortRuns(withBudget(t, tc.budget), t, tc.commander, cmd)
			t.Logf("%d runs of git --version: %v", shortRuns, elapsed)
			if elapsed > shortRunsBound {
				t.Errorf("%d short commands took %v, want under %v", shortRuns, elapsed, shortRunsBound)
			}
		})
	}
}

// TestHungChildIsKilledAtTheDeadline proves the deadline still ends a child
// that never exits on its own: Run returns long before the child would, no
// earlier than the budget, with the kill recorded.
func TestHungChildIsKilledAtTheDeadline(t *testing.T) {
	const budget = 500 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	start := time.Now()
	res, err := Watchdog{}.Run(ctx, &core.Command{Argv: []string{"bash", "-c", "exec sleep 60"}, Env: os.Environ()})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != sigkillExit || !res.TimedOut || res.Decoy {
		t.Errorf("result = exit %d timedOut %v decoy %v; want exit %d, timedOut true, decoy false",
			res.ExitCode, res.TimedOut, res.Decoy, sigkillExit)
	}
	if elapsed < budget || elapsed > hungKillBound {
		t.Errorf("Run took %v, want the kill between the %v budget and %v", elapsed, budget, hungKillBound)
	}
}

// withBudget is the test's context, under a deadline when budget is set.
func withBudget(t *testing.T, budget time.Duration) context.Context {
	t.Helper()
	if budget <= 0 {
		return t.Context()
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	t.Cleanup(cancel)
	return ctx
}

func timeShortRuns(ctx context.Context, t *testing.T, commander core.Commander, cmd *core.Command) time.Duration {
	t.Helper()
	start := time.Now()
	for range shortRuns {
		res, err := commander.Run(ctx, cmd)
		if err != nil || res.ExitCode != 0 || res.TimedOut {
			t.Fatalf("result = %+v, %v, want a clean exit", res, err)
		}
	}
	return time.Since(start)
}

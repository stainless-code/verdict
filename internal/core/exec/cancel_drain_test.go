package exec

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
)

// TestCancelEndsDescendantHoldingThePipe proves a context that ends while
// Wait is still draining a dead leader's pipe ends the descendant holding
// that pipe at once: Run returns well inside WaitDelay plus a grace, and
// the descendant is dead, for both commanders.
func TestCancelEndsDescendantHoldingThePipe(t *testing.T) {
	for _, tc := range []struct {
		commander core.Commander
		name      string
	}{
		{name: "watchdog", commander: Watchdog{}},
		{name: "runner", commander: Runner{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pidFile, elapsed := cancelDrain(t, tc.commander)
			if elapsed > waitDelay+time.Second {
				t.Errorf("Run returned %v after the cancel, want within WaitDelay plus a grace", elapsed)
			}
			assertPidDead(t, pidFile)
		})
	}
}

// cancelDrain runs a leader that exits at once leaving a pipe-holding
// descendant, cancels once that descendant is up, and reports how long Run
// took to return after the cancel.
func cancelDrain(t *testing.T, commander core.Commander) (string, time.Duration) {
	t.Helper()
	pidFile := filepath.ToSlash(filepath.Join(t.TempDir(), "holder.pid"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	vcmd := `exec sleep 30 & ` + pidReport(pidFile) + `; exit 0`
	done := make(chan error, 1)
	go func() {
		_, err := commander.Run(ctx, &core.Command{Argv: []string{"bash", "-c", vcmd}, Env: os.Environ()})
		done <- err
	}()
	readPid(t, pidFile)
	start := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(waitDelay + 5*time.Second):
		t.Fatal("Run did not return after the cancel ended its drain")
	}
	return pidFile, time.Since(start)
}

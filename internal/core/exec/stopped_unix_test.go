//go:build unix

package exec_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestStoppedMarksOnlyACommandTheContextEnded pins [core.Result.Stopped] on
// both commanders: set when a cancel ends a running command, unset when the
// command fails on its own.
//
// Break killed: not recording the stop leaves a killed command reading like one
// that failed by itself.
func TestStoppedMarksOnlyACommandTheContextEnded(t *testing.T) { //nolint:revive // one assertion over both commanders
	t.Parallel()
	for name, cmdr := range map[string]core.Commander{"watchdog": coreexec.Watchdog{}, "runner": coreexec.Runner{}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res, err := cmdr.Run(t.Context(), &core.Command{Argv: []string{"sh", "-c", "exit 3"}})
			if err != nil || res.ExitCode != 3 || res.Stopped {
				t.Errorf("its own failure = %+v, %v; want exit 3, not stopped", res, err)
			}

			ready := filepath.Join(t.TempDir(), "ready")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan core.Result, 1)
			go func() {
				res, err := cmdr.Run(ctx, &core.Command{Argv: []string{"sh", "-c", `: >"$0"; exec sleep 60`, ready}})
				if err != nil {
					t.Error(err)
				}
				done <- res
			}()
			testenv.Until(t, func() bool {
				_, err := os.Stat(ready)
				return err == nil
			})
			cancel()
			if res := <-done; !res.Stopped {
				t.Errorf("a canceled command = %+v, want stopped", res)
			}
		})
	}
}

// TestACallAfterTheContextEndedReportsTheContext pins what core/post relies on
// for a call that never starts: the error is the context's.
func TestACallAfterTheContextEndedReportsTheContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := coreexec.Runner{}.Run(ctx, &core.Command{Argv: []string{"true"}})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Run on an ended context = %v, want context.Canceled", err)
	}
}

//go:build unix

package run

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// brokenSandbox is a host whose sandbox check ends the given way.
type brokenSandbox struct {
	*hostScripted
	probe func(ctx context.Context) (core.Result, error)
}

func (f brokenSandbox) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if isProbe(cmd.Argv) {
		return f.probe(ctx)
	}
	return f.hostScripted.Run(ctx, cmd)
}

// TestLinuxReviewRefusesWhenTheSandboxCheckDoesNotPass: bubblewrap is there,
// so the launch was meant to be sandboxed. claude would otherwise run in the
// host's network on a check that was only slow.
func TestLinuxReviewRefusesWhenTheSandboxCheckDoesNotPass(t *testing.T) {
	t.Parallel()
	linuxOnly(t)
	for name, tc := range map[string]struct {
		err  error
		want string
		res  core.Result
	}{
		"a stalled check":        {res: core.Result{TimedOut: true, ExitCode: -1}, want: "did not finish its probe"},
		"a check that errs":      {err: errors.New("fork failed"), want: "could not start (fork failed)"},
		"a check that exits bad": {res: core.Result{ExitCode: 1, Stderr: "bwrap: no uid map"}, want: "could not create the sandbox"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req, cmdr := sandboxRequest(t, "claude", lookEverything)
			req.Commander = brokenSandbox{cmdr, func(context.Context) (core.Result, error) { return tc.res, tc.err }}
			_, ref := Run(t.Context(), req)
			assertUnavailable(t, ref, tc.want)
			assertUnavailable(t, ref, "--allow-unsandboxed-review")
			if cmdr.calls != 0 {
				t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
			}
		})
	}
}

// probeAfter runs the check against a host that answers it after wait.
func probeAfter(t *testing.T, wait time.Duration) (why string) {
	t.Helper()
	req, cmdr := sandboxRequest(t, "claude", lookEverything)
	req.Commander = brokenSandbox{cmdr, func(context.Context) (core.Result, error) {
		time.Sleep(wait)
		return core.Result{}, nil
	}}
	st := &state{req: req}
	why, err := st.probeBox(t.Context(), &reviewBox{mechanism: hostsandbox.BwrapTool, runner: "/usr/bin/bwrap"})
	if err != nil {
		t.Fatal(err)
	}
	return why
}

// TestSandboxCheckAnsweringLateDoesNotPass: a success that arrives after the
// deadline proves nothing about a launch that has one.
func TestSandboxCheckAnsweringLateDoesNotPass(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		if why := probeAfter(t, reviewProbeTimeout+time.Second); why == "" {
			t.Error("a late success passed the check")
		}
		if why := probeAfter(t, time.Second); why != "" {
			t.Errorf("a check inside its deadline failed: %s", why)
		}
	})
}

// secondProbe records the deadline each check was given.
func secondProbe(t *testing.T, deadlines *[]time.Duration) core.Commander {
	t.Helper()
	_, cmdr := sandboxRequest(t, "claude", lookEverything)
	return brokenSandbox{cmdr, func(ctx context.Context) (core.Result, error) {
		deadline, _ := ctx.Deadline()
		*deadlines = append(*deadlines, time.Until(deadline))
		time.Sleep(reviewProbeTimeout - time.Second)
		return core.Result{ExitCode: 1}, nil
	}}
}

// TestSecondSandboxCheckHasItsOwnDeadline: what the first one used is not
// taken from the one that names the cause.
func TestSecondSandboxCheckHasItsOwnDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		req, _ := sandboxRequest(t, "claude", lookEverything)
		var deadlines []time.Duration
		req.Commander = secondProbe(t, &deadlines)
		st := &state{req: req}
		box := &reviewBox{mechanism: hostsandbox.BwrapTool, runner: "/usr/bin/bwrap"}
		if _, err := st.probeBox(t.Context(), box); err != nil {
			t.Fatal(err)
		}
		if want := []time.Duration{reviewProbeTimeout, reviewProbeTimeout}; !slices.Equal(deadlines, want) {
			t.Errorf("deadlines = %v, want %v", deadlines, want)
		}
	})
}

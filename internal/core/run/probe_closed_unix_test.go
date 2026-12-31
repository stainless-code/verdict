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
			assertUnavailable(t, ref, "let bubblewrap create user and network namespaces")
			assertSafeWay(t, ref, sandboxHint)
			if cmdr.calls != 0 {
				t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
			}
		})
	}
}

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

func TestSandboxCheckAnsweringLateDoesNotPass(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		if why := probeAfter(t, hostsandbox.ProbeTime+time.Second); why == "" {
			t.Error("a late success passed the check")
		}
		if why := probeAfter(t, time.Second); why != "" {
			t.Errorf("a check inside its deadline failed: %s", why)
		}
	})
}

func secondProbe(t *testing.T, deadlines *[]time.Duration) core.Commander {
	t.Helper()
	_, cmdr := sandboxRequest(t, "claude", lookEverything)
	return brokenSandbox{cmdr, func(ctx context.Context) (core.Result, error) {
		deadline, _ := ctx.Deadline()
		*deadlines = append(*deadlines, time.Until(deadline))
		time.Sleep(hostsandbox.ProbeTime - time.Second)
		return core.Result{ExitCode: 1}, nil
	}}
}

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
		if want := []time.Duration{hostsandbox.ProbeTime, hostsandbox.ProbeTime}; !slices.Equal(deadlines, want) {
			t.Errorf("deadlines = %v, want %v", deadlines, want)
		}
	})
}

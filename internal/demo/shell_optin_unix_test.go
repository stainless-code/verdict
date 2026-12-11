//go:build unix

package demo

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestDemoReviewsWithAShellAgentOnlyOnTheOptIn(t *testing.T) {
	writes := "printf '%s' '" + cleanReview + "' >.verdict/state/local-demo/review.json"
	t.Run("default", func(t *testing.T) {
		demoCheckout(t, "codex", writes)
		runDecliningDemo(t, "agent-has-shell", "--agent", "codex")
	})
	t.Run("opted in", func(t *testing.T) {
		demoCheckout(t, "codex", writes)
		r, out, diag := newRunner(t, false)
		env := map[string]string{"HOME": os.Getenv("HOME"), "XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME")}
		code := Run(t.Context(), r, []string{"--agent", "codex", "--allow-agent-shell"},
			readcommon.Request{Runtime: &core.Runtime{Env: env}})
		testenv.SkipRefusedSandbox(t, out.String()+diag.String())
		if code != cli.ExitOK {
			t.Fatalf("exit = %d, want a review\nstdout: %s\nstderr: %s", code, out, diag)
		}
		if !strings.Contains(diag.String(), "--allow-agent-shell: agent 'codex'") {
			t.Errorf("demo does not warn of the shell:\n%s", diag)
		}
	})
}

func TestDemoReviewsWithCursorOnlyOnBothOptIns(t *testing.T) {
	writes := "printf '%s' '" + cleanReview + "' >.verdict/state/local-demo/review.json"
	for name, tc := range map[string]struct {
		code string
		args []string
	}{
		"neither":      {code: "agent-runs-code"},
		"shell only":   {code: "agent-runs-code", args: []string{"--allow-agent-shell"}},
		"tooling only": {code: "agent-has-shell", args: []string{"--allow-agent-tooling"}},
	} {
		t.Run(name, func(t *testing.T) {
			demoCheckout(t, "cursor-agent", writes)
			runDecliningDemo(t, tc.code, append([]string{"--agent", "cursor"}, tc.args...)...)
		})
	}
	t.Run("both", func(t *testing.T) {
		demoCheckout(t, "cursor-agent", writes)
		assertDemoReviewsWithCursor(t)
	})
}

func assertDemoReviewsWithCursor(t *testing.T) {
	t.Helper()
	r, out, diag := newRunner(t, false)
	env := map[string]string{"HOME": os.Getenv("HOME"), "XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME")}
	code := Run(t.Context(), r, []string{"--agent", "cursor", "--allow-agent-tooling", "--allow-agent-shell"},
		readcommon.Request{Runtime: &core.Runtime{Env: env}})
	said := out.String() + diag.String()
	if runtime.GOOS == "linux" {
		assertPastBothGates(t, r.RefusalCode(), said)
		return
	}
	testenv.SkipRefusedSandbox(t, said)
	if code != cli.ExitOK {
		t.Fatalf("exit = %d, want a review\nstdout: %s\nstderr: %s", code, out, diag)
	}
	for _, want := range []string{
		"--allow-agent-tooling: agent 'cursor'",
		"--finders 1 --allow-agent-tooling --allow-agent-shell",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("demo does not say %q:\n%s", want, said)
		}
	}
}

func assertPastBothGates(t *testing.T, refusal, said string) {
	t.Helper()
	if refusal == "agent-has-shell" || refusal == "agent-runs-code" {
		t.Fatalf("an opt-in did not reach its gate: %s\n%s", refusal, said)
	}
	for _, want := range []string{"--allow-agent-tooling: agent 'cursor'", "--allow-agent-shell: agent 'cursor'"} {
		if !strings.Contains(said, want) {
			t.Errorf("demo does not warn %q:\n%s", want, said)
		}
	}
}

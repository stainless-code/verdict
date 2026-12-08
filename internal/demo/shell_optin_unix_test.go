//go:build unix

package demo

import (
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestDemoReviewsWithAShellAgentOnlyOnTheOptIn proves demo refuses an agent
// whose model has a shell, and runs it, saying so, with --allow-agent-shell.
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

// TestDemoReviewsWithCursorOnlyOnBothOptIns proves demo takes the tooling
// opt-in too: cursor needs it and the shell one, and either alone refuses.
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
	testenv.SkipRefusedSandbox(t, said)
	if code != cli.ExitOK {
		t.Fatalf("exit = %d, want a review\nstdout: %s\nstderr: %s", code, out, diag)
	}
	for _, want := range []string{
		"--allow-agent-tooling: agent 'cursor'",
		// The command the demo prints to repeat the review must run as is.
		"--finders 1 --allow-agent-tooling --allow-agent-shell",
	} {
		if !strings.Contains(said, want) {
			t.Errorf("demo does not say %q:\n%s", want, said)
		}
	}
}

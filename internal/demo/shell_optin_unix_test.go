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

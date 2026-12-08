//go:build unix

package drain

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestDrainDraftsWithAShellAgentOnlyOnTheOptIn proves drain refuses an agent
// whose model has a shell, and runs it, saying so, with --allow-agent-shell.
func TestDrainDraftsWithAShellAgentOnlyOnTheOptIn(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		out, _, _ := drainWithCodex(t)
		refusalMessage(t, out, "agent-has-shell")
	})
	t.Run("opted in", func(t *testing.T) {
		out, diag, code := drainWithCodex(t, "--allow-agent-shell")
		testenv.SkipRefusedSandbox(t, out+diag)
		if code != cli.ExitOK {
			t.Fatalf("exit = %d, want a draft\nout: %s\ndiag: %s", code, out, diag)
		}
		if !strings.Contains(out, "--allow-agent-shell: agent 'codex'") {
			t.Errorf("the envelope does not warn of the shell:\n%s", out)
		}
	})
}

func drainWithCodex(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	root, _ := setupDrainBundle(t)
	installDrainAgent(t, "codex", draftsScript("Answer one."))
	cmdr := &drainHostStub{pageJSON: onePendingPageJSON(), self: "verdict-bot", forbidWrites: forbidHostWrites(t)}
	return runDrainTest(t, root, cmdr, append([]string{"--agent", "codex"}, args...))
}

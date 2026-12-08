//go:build unix

package drain

import (
	"encoding/json"
	"runtime"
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

// TestDrainDraftsWithCursorOnlyOnBothOptIns proves drain takes the tooling
// opt-in too: cursor needs it and the shell one, and either alone refuses.
func TestDrainDraftsWithCursorOnlyOnBothOptIns(t *testing.T) {
	for name, tc := range map[string]cursorRefusal{
		"neither":      {code: "agent-runs-code", names: "--allow-agent-shell"},
		"shell only":   {code: "agent-runs-code", args: []string{"--allow-agent-shell"}},
		"tooling only": {code: "agent-has-shell", args: []string{"--allow-agent-tooling"}},
	} {
		t.Run(name, func(t *testing.T) { assertDrainRefusesCursor(t, tc) })
	}
	t.Run("both", assertDrainDraftsWithCursor)
}

// cursorRefusal is one set of flags that must not start cursor.
type cursorRefusal struct {
	code, names string
	args        []string
}

func assertDrainRefusesCursor(t *testing.T, tc cursorRefusal) {
	t.Helper()
	out, _, _ := drainWith(t, "cursor", "cursor-agent", tc.args...)
	if message := refusalMessage(t, out, tc.code); !strings.Contains(message, tc.names) {
		t.Errorf("the refusal does not name %s:\n%s", tc.names, message)
	}
}

func assertDrainDraftsWithCursor(t *testing.T) {
	t.Helper()
	out, diag, code := drainWith(t, "cursor", "cursor-agent", "--allow-agent-tooling", "--allow-agent-shell")
	// Linux refuses cursor further on: it is not verified behind the review
	// sandbox's proxy there. Both opt-ins still have to clear their gates.
	if runtime.GOOS == "linux" {
		assertPastBothGates(t, out)
		return
	}
	testenv.SkipRefusedSandbox(t, out+diag)
	if code != cli.ExitOK {
		t.Fatalf("exit = %d, want a draft\nout: %s\ndiag: %s", code, out, diag)
	}
	if !strings.Contains(out, "--allow-agent-tooling: agent 'cursor'") {
		t.Errorf("the envelope does not warn of the tooling:\n%s", out)
	}
}

// assertPastBothGates holds out to both opt-ins having been taken, and to any
// refusal after them being neither of the two they answer.
func assertPastBothGates(t *testing.T, out string) {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("envelope = %s: %v", out, err)
	}
	if env.Error.Code == "agent-has-shell" || env.Error.Code == "agent-runs-code" {
		t.Fatalf("an opt-in did not reach its gate:\n%s", out)
	}
	for _, want := range []string{"--allow-agent-tooling: agent 'cursor'", "--allow-agent-shell: agent 'cursor'"} {
		if !strings.Contains(out, want) {
			t.Errorf("the envelope does not warn %q:\n%s", want, out)
		}
	}
}

func drainWithCodex(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	return drainWith(t, "codex", "codex", args...)
}

// drainWith drafts with agent, whose binary a script that answers stands in
// for.
func drainWith(t *testing.T, agent, binary string, args ...string) (string, string, int) {
	t.Helper()
	root, _ := setupDrainBundle(t)
	installDrainAgent(t, binary, draftsScript("Answer one."))
	cmdr := &drainHostStub{pageJSON: onePendingPageJSON(), self: "verdict-bot", forbidWrites: forbidHostWrites(t)}
	return runDrainTest(t, root, cmdr, append([]string{"--agent", agent}, args...))
}

//go:build unix

package drain

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestDrainHintNamesOnlyDrainsFlagsAndFiles holds drain's `try:` lines against
// what drain really has: it takes --agent and agent arguments but no --print,
// records launcher.json, and drafts drain.replies.json rather than a review.
func TestDrainHintNamesOnlyDrainsFlagsAndFiles(t *testing.T) {
	for _, tc := range []struct {
		code  string
		exit  string
		names []string
	}{
		{code: "agent-failed", exit: "1", names: []string{"--", "--agent", "launcher.json"}},
		{code: "no-review-artifact", exit: "0", names: []string{"--", "--agent", "drain.replies.json", "launcher.json"}},
	} {
		t.Run(tc.code, func(t *testing.T) { checkDrainHint(t, tc.code, tc.exit, tc.names) })
	}
}

func TestDrainUsageLimitHintNamesOnlyAgent(t *testing.T) {
	root, _ := setupDrainBundle(t)
	installDrainAgent(t, "claude", "echo \"You've hit your limit · resets 4pm (UTC)\" >&2\nexit 1")
	cmdr := &drainHostStub{pageJSON: onePendingPageJSON(), self: "verdict-bot"}
	out, _, _ := runDrainTest(t, root, cmdr, []string{"--agent", "claude"})
	message := refusalMessage(t, out, "agent-failed")
	if got := testkit.HintNames(message); !slices.Equal(got, []string{"--agent"}) ||
		!strings.Contains(message, "the agent hit its usage limit") {
		t.Errorf("hint names %q, want the usage limit hint with --agent:\n%s", got, message)
	}
}

// TestDrainLaunchRefusalsNameOnlyDrainsFlags drives the refusals a draft
// agent can put drain in through the shipped services, so each line is held
// against a code drain really emits.
func TestDrainLaunchRefusalsNameOnlyDrainsFlags(t *testing.T) {
	// No agent with an identity probe is verified for the Linux review
	// sandbox's network, so there kilo stops before its probe.
	unprobed := "agent-mismatch"
	if runtime.GOOS == "linux" {
		unprobed = "review-sandbox-unavailable"
	}
	for _, tc := range []struct {
		code   string
		agent  string
		script string
		args   []string
		names  []string
	}{
		{code: unprobed, agent: "kilo", script: "echo another tool", names: []string{"--agent"}},
		{code: "agent-runs-code", agent: "crush", script: "exit 1", names: []string{"--agent", "--allow-agent-tooling"}},
		{code: "agent-has-shell", agent: "codex", script: "exit 1", names: []string{"--agent", "--allow-agent-shell"}},
		{
			code:   "stale-review-artifact",
			script: draftsScript("Answer one.") + `touch -t 202001010000 "$target"`,
			names:  []string{"drain.replies.json"},
		},
		{
			code: "post-secret-shaped", script: draftsScript("key AKIAIOSFODNN7EXAMPLE"),
			args: []string{"--post"}, names: []string{"--post", "drain.replies.json"},
		},
	} {
		t.Run(tc.code, func(t *testing.T) {
			agent := cmp.Or(tc.agent, "claude")
			root, _ := setupDrainBundle(t)
			installDrainAgent(t, agent, tc.script)
			cmdr := &drainHostStub{pageJSON: onePendingPageJSON(), self: "verdict-bot", forbidWrites: forbidHostWrites(t)}
			out, _, _ := runDrainTest(t, root, cmdr, append([]string{"--agent", agent}, tc.args...))
			message := refusalMessage(t, out, tc.code)
			if got := testkit.HintNames(message); !slices.Equal(got, tc.names) {
				t.Errorf("try: line names %q, want %q\n%s", got, tc.names, message)
			}
		})
	}
}

// draftsScript is a draft agent that answers the one pending thread with body.
func draftsScript(body string) string {
	return `prompt=""
for arg in "$@"; do prompt="$arg"; done
target="${prompt#*Write exactly one file, }"
target="${target%%,*}"
digest="$(sed -n 's/.*"plan_digest": *"\([^"]*\)".*/\1/p' "$(dirname "$target")/drain.json" | head -n 1)"
printf '{"schema_version":"1","plan_digest":"%s","replies":[{"thread_id":"PRRT_1","waiting_comment_id":"102","disposition":"answer","body":"` + body + `"}]}\n' "$digest" >"$target"
`
}

// TestDrainAcceptsTheFlagsItsLaunchHintsName keeps the names above honest: a
// flag drain's parser stopped taking must leave its hints too.
func TestDrainAcceptsTheFlagsItsLaunchHintsName(t *testing.T) {
	diag := &strings.Builder{}
	r := &cli.Runner{Diag: diag}
	if _, bad := CheckFlags(r, []string{
		"--agent", "claude", "--allow-agent-tooling", "--allow-agent-shell", "--post", "--", "--model", "small",
	}); bad {
		t.Errorf("drain refuses flags its hints name: %s", diag)
	}
}

func checkDrainHint(t *testing.T, wantCode, exit string, names []string) {
	t.Helper()
	root, dir := setupDrainBundle(t)
	installDrainAgent(t, "claude", "echo 'stub: declined' >&2\nexit "+exit)
	cmdr := &drainHostStub{pageJSON: onePendingPageJSON(), self: "verdict-bot"}
	out, diag, code := runDrainTest(t, root, cmdr, []string{"--agent", "claude"})
	if code != cli.ExitRefused {
		t.Fatalf("exit = %d, want a refusal\n%s", code, diag)
	}
	message := refusalMessage(t, out, wantCode)
	if got := testkit.HintNames(message); !slices.Equal(got, names) {
		t.Errorf("try: line names %q, want %q\n%s", got, names, message)
	}
	tail, err := os.ReadFile(filepath.Join(dir, "launcher.json"))
	if err != nil || !strings.Contains(string(tail), "stub: declined") {
		t.Errorf("launcher.json = %q (%v), want the agent's own words", tail, err)
	}
}

// installDrainAgent puts script on PATH as the agent binary named agent.
func installDrainAgent(t *testing.T, agent, script string) {
	t.Helper()
	isolateAgentEnv(t)
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, agent), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func refusalMessage(t *testing.T, out, wantCode string) string {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || env.Error.Code != wantCode {
		t.Fatalf("envelope = %s (%v), want error %s", out, err, wantCode)
	}
	return env.Error.Message
}

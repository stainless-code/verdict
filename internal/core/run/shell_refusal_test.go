package run

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

// TestReviewRefusesAModelWithAShell pins the refusal, before anything starts,
// of a row whose model a review cannot deny a shell: one it leaves
// unrestricted, and codex, whose shell is only confined.
func TestReviewRefusesAModelWithAShell(t *testing.T) {
	t.Parallel()
	const tail = "; a review runs no command its model writes"
	for _, tc := range []struct{ agent, why string }{
		{"codex", "runs the commands its model writes in a sandbox, which confines them and does not deny them"},
		{"gemini", "gives its model a shell, and nothing verdict can set is verified to deny it"},
		{"goose", "gives its model a shell, and nothing verdict can set is verified to deny it"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			assertShellRefusal(t, tc.agent, "agent '"+tc.agent+"' "+tc.why+tail)
		})
	}
}

// assertShellRefusal fails unless a review of agent refuses with the message
// before anything starts.
func assertShellRefusal(t *testing.T, agent, message string) {
	t.Helper()
	req, cmdr := sandboxRequest(t, agent, lookEverything)
	req.AllowAgentShell = false
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "agent-has-shell" || ref.Message != message {
		t.Fatalf("refusal = %v, want agent-has-shell: %s", ref, message)
	}
	if len(cmdr.argvs) != 0 {
		t.Errorf("started %q before refusing", cmdr.argvs)
	}
}

// TestReviewRefusesASettingsAgentThatDeclaresNoPosture proves an agent from
// your settings reviews only on an opt-in until it says it has no shell.
func TestReviewRefusesASettingsAgentThatDeclaresNoPosture(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	agent := &probingAgent{act: func(*core.Command) {}}
	req := request(root, agent)
	req.Agent, req.AllowAgentTooling = "local", true
	_, ref := WithAgents(t.Context(), req, []config.PersonalAgent{operatorDef("local")})
	if ref == nil || ref.Code != "agent-has-shell" ||
		!strings.Contains(ref.Message, "is defined in your settings without shell \"none\"") {
		t.Fatalf("refusal = %v, want agent-has-shell naming the missing declaration", ref)
	}
	if n := len(agent.launches()); n != 0 {
		t.Errorf("launches = %d, want none", n)
	}
}

// TestRefusalNamesBothOptInsARowNeeds proves a row that runs code both ways
// says so at the first refusal.
func TestRefusalNamesBothOptInsARowNeeds(t *testing.T) {
	t.Parallel()
	req, _ := sandboxRequest(t, "crush", lookEverything)
	req.AllowAgentShell = false
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "agent-runs-code" || !strings.Contains(ref.Message, "--allow-agent-shell") {
		t.Fatalf("refusal = %v, want agent-runs-code naming --allow-agent-shell too", ref)
	}
}

// TestReviewDeniesTheModelItsShell pins what a launch carries on rows with no
// shell, which review without any opt-in.
func TestReviewDeniesTheModelItsShell(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent, probe, want string
	}{
		{agent: "continue", want: "--exclude Bash"},
		{agent: "neovate", want: `--tools={"bash":false,"bash_output":false,"kill_bash":false}`},
		{agent: "kode", want: "--tools=Read,Glob,Grep,Edit,Write"},
		{agent: "qwen", want: "--exclude-tools=run_shell_command,monitor --input-format=text"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			argv := toolingRun(t, tc.agent, tc.probe, "UNRELATED=1", false).launches()[0].Argv
			if got := strings.Join(argv, " "); !strings.Contains(got, tc.want) {
				t.Errorf("argv = %q lacks %q", argv[:len(argv)-1], tc.want)
			}
		})
	}
}

// TestReviewRunsOpenCodeAsAnAgentWithoutAShell proves the denial is set over
// the operator's settings, on an agent of verdict's own whose rules come
// after nothing of theirs, with their other settings kept.
func TestReviewRunsOpenCodeAsAnAgentWithoutAShell(t *testing.T) {
	t.Parallel()
	have := `OPENCODE_CONFIG_CONTENT={"agent":{"mine":{"mode":"primary"}},"default_agent":"mine","model":"mine/one"}`
	env := unnamed(toolingRun(t, "opencode", "", have, false).launches()[0].Env)
	want := `OPENCODE_CONFIG_CONTENT={"agent":{"mine":{"mode":"primary"},"verdict-review":` +
		`{"mode":"primary","permission":{"bash":"deny","task":"deny"}}},"default_agent":"verdict-review",` +
		`"formatter":false,"lsp":false,"model":"mine/one"}`
	if !slices.Contains(env, want) {
		got := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
			return !strings.HasPrefix(kv, "OPENCODE_CONFIG_CONTENT=")
		})
		t.Errorf("env = %q, want %q", got, want)
	}
}

// TestLinuxRunsCodexInVerdictsSandbox proves the default Linux launch is
// wrapped, with codex's own sandbox off, and never both.
func TestLinuxRunsCodexInVerdictsSandbox(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("only Linux wraps codex")
	}
	req, cmdr := sandboxRequest(t, "codex", lookEverything)
	req.AllowAgentShell = true
	resp := runBoxed(t, req)
	assertPosture(t, resp, "bwrap", "sandboxed")
	argv := strings.Join(cmdr.cmd.Argv, " ")
	if !strings.Contains(argv, "--sandbox danger-full-access") || strings.Contains(argv, "workspace-write") {
		t.Errorf("launch argv = %q, want codex's own sandbox off inside verdict's", argv)
	}
}

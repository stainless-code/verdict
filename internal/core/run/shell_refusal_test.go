package run

import (
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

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

func TestRefusalNamesBothOptInsARowNeeds(t *testing.T) {
	t.Parallel()
	req, _ := sandboxRequest(t, "crush", lookEverything)
	req.AllowAgentShell = false
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "agent-runs-code" || !strings.Contains(ref.Message, "--allow-agent-shell") {
		t.Fatalf("refusal = %v, want agent-runs-code naming --allow-agent-shell too", ref)
	}
}

func TestReviewDeniesTheModelItsShell(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent, probe, want string
	}{
		{agent: "neovate", probe: "--tools <json>", want: `--tools={"bash":false,"bash_output":false,"kill_bash":false,"fetch":false}`},
		{agent: "kode", want: "--tools=Read,Glob,Grep,Edit,Write"},
		{agent: "qwen", want: "--allowed-mcp-server-names=none-in-a-review --exclude-tools=run_shell_command,monitor,web_fetch,web_search --input-format=text"},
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

func TestReviewRunsOpenCodeAsAnAgentWithoutAShell(t *testing.T) {
	t.Parallel()
	have := `OPENCODE_CONFIG_CONTENT={"agent":{"mine":{"mode":"primary"}},"default_agent":"mine","model":"mine/one"}`
	env := unnamed(toolingRun(t, "opencode", "", have, false).launches()[0].Env)
	want := `OPENCODE_CONFIG_CONTENT={"agent":{"mine":{"mode":"primary"},"verdict-review":` +
		`{"mode":"primary","permission":{"*":"deny","edit":{"*":"deny",".verdict/state/42/*":"allow"},"glob":"allow","grep":"allow","list":"allow","read":{"*":"allow","*.env":"deny","*.env.*":"deny","*.env.example":"allow"},"skill":"allow"}}},"default_agent":"verdict-review",` +
		`"formatter":false,"lsp":false,"model":"mine/one"}`
	if !slices.Contains(env, want) {
		got := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
			return !strings.HasPrefix(kv, "OPENCODE_CONFIG_CONTENT=")
		})
		t.Errorf("env = %q, want %q", got, want)
	}
}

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

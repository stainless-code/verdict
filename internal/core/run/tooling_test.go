package run

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

// optIn gives a request the opt-ins its agent reviews only on, a
// settings-defined one included, for tests of what happens after that.
func optIn(req *core.RunRequest) {
	def, ok := lookupAgent(req.Agent)
	req.AllowShell = !ok || def.Tooling.Refusal() != ""
	req.AllowAgentShell = true
}

// openCodeAgent is the settings that deny opencode's model its shell, set
// beside the tooling switches in the same variable.
const openCodeAgent = `"agent":{"verdict-review":{"mode":"primary","permission":{"bash":"deny","task":"deny"}}},` +
	`"default_agent":"verdict-review"`

// TestReviewTurnsAgentToolingOff pins each row's tooling switch, set over
// whatever the operator's environment says, on the launch and on the identity
// probe, which is not sandboxed. A settings object keeps the operator's other
// keys.
func TestReviewTurnsAgentToolingOff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		agent string
		match string
		have  string
		want  string
	}{
		{
			name: "opencode keeps your other settings", agent: "opencode",
			have: `OPENCODE_CONFIG_CONTENT={"lsp":true,"formatter":{"x":{"command":["x"]}},"model":"mine/one"}`,
			want: `OPENCODE_CONFIG_CONTENT={` + openCodeAgent + `,"formatter":false,"lsp":false,"model":"mine/one"}`,
		},
		{
			name: "opencode without any", agent: "opencode",
			have: "OPENCODE_CONFIG_CONTENT=",
			want: `OPENCODE_CONFIG_CONTENT={` + openCodeAgent + `,"formatter":false,"lsp":false}`,
		},
		{
			name: "kilo, which takes no value of yours", agent: "kilo", match: "--cloud-fork",
			have: "KILO_CONFIG_CONTENT=",
			want: `KILO_CONFIG_CONTENT={"agent":{"verdict-review":{"mode":"primary","permission":` +
				`{"background_process":"deny","bash":"deny","task":"deny"}}},"default_agent":"verdict-review",` +
				`"formatter":false,"lsp":false}`,
		},
		{
			name: "qwen", agent: "qwen",
			have: "QWEN_CODE_DISABLE_LSP=0",
			want: "QWEN_CODE_DISABLE_LSP=1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent := toolingRun(t, tc.agent, tc.match, tc.have, false)
			assertEnvScrubbed(t, tc.agent+"'s launch", unnamed(agent.launches()[0].Env), []string{tc.want})
			if tc.match != "" {
				assertEnvScrubbed(t, tc.agent+"'s probe", unnamed(agent.probeEnv), []string{tc.want})
			}
		})
	}
}

// TestAllowShellLeavesAgentToolingAlone proves the opt-in hands the CLI its
// own tooling back with the shell.
func TestAllowShellLeavesAgentToolingAlone(t *testing.T) {
	t.Parallel()
	for agent, have := range map[string]string{
		"opencode": `OPENCODE_CONFIG_CONTENT={"lsp":true}`,
		"qwen":     "QWEN_CODE_DISABLE_LSP=0",
		"kilo":     "KILO_CONFIG_CONTENT=not JSON",
	} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			match := ""
			if agent == "kilo" {
				match = "--cloud-fork"
			}
			ran := toolingRun(t, agent, match, have, true)
			assertEnvScrubbed(t, agent+"'s launch", ran.launches()[0].Env, []string{have})
		})
	}
}

// toolingRun reviews as agent with the operator's environment holding have.
func toolingRun(t *testing.T, name, probeMatch, have string, shell bool) *probingAgent {
	t.Helper()
	root := confinedRoot(t)
	act := func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }
	agent := &probingAgent{act: act, match: probeMatch}
	req := request(root, agent)
	req.Agent, req.AllowShell = name, shell
	req.Environ = append(req.Environ, have)
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	return agent
}

// TestReviewDeniesClaudeItsLanguageServers pins the two flags that keep
// claude from starting one: the denial names the tool, and the write grant
// covers no file a language server serves.
func TestReviewDeniesClaudeItsLanguageServers(t *testing.T) {
	t.Parallel()
	argv := toolingRun(t, "claude", "", "UNRELATED=1", false).launches()[0].Argv
	for _, want := range []string{
		"--disallowedTools=Bash,PowerShell,LSP",
		"--allowedTools=Edit(./.verdict/state/42/**/*.json)",
	} {
		if !slices.Contains(argv, want) {
			t.Errorf("argv = %q lacks %q", argv[:len(argv)-1], want)
		}
	}
}

// TestReviewRefusesSettingsThatCannotBeSwitched proves a settings variable
// verdict cannot turn tooling off in stops the review: nothing starts.
func TestReviewRefusesSettingsThatCannotBeSwitched(t *testing.T) {
	t.Parallel()
	for _, have := range []string{`[1]`, `null`, `{"lsp":`, `{} {}`, `{/* JSONC */}`} {
		t.Run(have, func(t *testing.T) {
			t.Parallel()
			assertUnswitchable(t, have)
		})
	}
}

func assertUnswitchable(t *testing.T, have string) {
	t.Helper()
	root := confinedRoot(t)
	agent := &viewAgent{act: func(*core.Command) {}}
	req := request(root, agent)
	req.Agent, req.AllowAgentTooling = "opencode", true
	req.Environ = append(req.Environ, "OPENCODE_CONFIG_CONTENT="+have)
	_, ref := Run(t.Context(), req)
	want := "OPENCODE_CONFIG_CONTENT must be a JSON object for a review to turn off formatters and language servers in it"
	if ref == nil || ref.Code != "agent-runs-code" || !strings.Contains(ref.Message, want) {
		t.Fatalf("refusal = %v, want agent-runs-code saying %q", ref, want)
	}
	if n := len(agent.launches()); n != 0 {
		t.Errorf("launches = %d, want none", n)
	}
}

// TestSettingsOffKeepsNestedOrder proves the operator's other values keep
// their own key order, which a permission table reads as precedence.
func TestSettingsOffKeepsNestedOrder(t *testing.T) {
	t.Parallel()
	got, err := settingsOff(`{"permission": {"z": "deny", "a": "allow"}, "n": 12345678901234567890}`, []string{"lsp"})
	want := `{"lsp":false,"n":12345678901234567890,"permission":{"z":"deny","a":"allow"}}`
	if err != nil || got != want {
		t.Errorf("settingsOff = %s, %v; want %s", got, err, want)
	}
}

// TestEnvValueReadsTheEntryAChildWould pins the last entry winning, and the
// name's case counting only where the platform reads it.
func TestEnvValueReadsTheEntryAChildWould(t *testing.T) {
	t.Parallel()
	env := []string{"NAME=first", "NAME=second", "name=third"}
	if got := envValue(env, "NAME", false); got != "second" {
		t.Errorf("case-sensitive = %q, want second", got)
	}
	if got := envValue(env, "NAME", true); got != "third" {
		t.Errorf("any case = %q, want third", got)
	}
}

// TestReviewNeedsAnOptInForToolingNothingTurnsOff pins the refusal, before
// anything starts, its identity probe included.
func TestReviewNeedsAnOptInForToolingNothingTurnsOff(t *testing.T) {
	t.Parallel()
	const tail = "; a review with the shell denied starts no tooling that runs code from the reviewed tree"
	// Every verb takes both opt-ins, so a row that needs both says so at once.
	const shell = " (its model also has a shell a review cannot deny, which needs --allow-agent-shell)"
	for _, tc := range []struct {
		agent string
		want  string
	}{
		{"crush", "agent 'crush' starts the language servers you configure, when it reads a file one covers, " +
			"and no switch turns that off" + tail + shell},
		{"bob", "agent 'bob' may start tooling of its own: its source is closed, " +
			"and nothing read says what it starts or how to stop it" + tail},
		{"local", "agent 'local' is defined in your settings, so nothing says what tooling it starts by itself" +
			tail + shell},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			assertRefusedUnstarted(t, tc.agent, tc.want)
		})
		t.Run(tc.agent+" with the shell", func(t *testing.T) {
			t.Parallel()
			assertLaunches(t, tc.agent, true, false, 1)
		})
		t.Run(tc.agent+" print", func(t *testing.T) {
			t.Parallel()
			assertLaunches(t, tc.agent, false, true, 0)
		})
	}
}

func assertRefusedUnstarted(t *testing.T, name, want string) {
	t.Helper()
	ref, agent := optInRun(t, name, false, false)
	if ref == nil || ref.Code != "agent-runs-code" || ref.Message != want {
		t.Fatalf("refusal = %v, want agent-runs-code: %s", ref, want)
	}
	if len(agent.launches()) != 0 || agent.probeEnv != nil {
		t.Errorf("launches = %d, probed = %v; want nothing started", len(agent.launches()), agent.probeEnv != nil)
	}
}

func assertLaunches(t *testing.T, name string, shell, printOnly bool, want int) {
	t.Helper()
	ref, agent := optInRun(t, name, shell, printOnly)
	if ref != nil || len(agent.launches()) != want {
		t.Fatalf("refusal = %v, launches = %d; want %d", ref, len(agent.launches()), want)
	}
}

// TestAllowAgentToolingAcceptsTheRowAndNothingElse proves the narrow opt-in
// launches a refused row with a warning, keeping its shell denial and every
// switch another row has.
func TestAllowAgentToolingAcceptsTheRowAndNothingElse(t *testing.T) {
	t.Parallel()
	bob := toolingOptInRun(t, "bob", "UNRELATED=1")
	if argv := bob.agent.launches()[0].Argv; !slices.Contains(argv, "--disable-tool-groups") {
		t.Errorf("bob argv = %q lacks its shell denial", argv[:len(argv)-1])
	}
	assertWarned(t, bob.warnings, "--allow-agent-tooling: agent 'bob' may start tooling of its own: "+
		"its source is closed, and nothing read says what it starts or how to stop it — "+
		"it may run code from the reviewed tree")

	qwen := toolingOptInRun(t, "qwen", "QWEN_CODE_DISABLE_LSP=0")
	assertEnvScrubbed(t, "qwen's launch", qwen.agent.launches()[0].Env, []string{"QWEN_CODE_DISABLE_LSP=1"})
	if slices.ContainsFunc(qwen.warnings, func(w string) bool { return strings.Contains(w, "--allow-agent-tooling") }) {
		t.Errorf("warnings = %q, want none about a row whose tooling is off", qwen.warnings)
	}
}

type toolingOptIn struct {
	agent    *probingAgent
	warnings []string
}

func toolingOptInRun(t *testing.T, name, have string) toolingOptIn {
	t.Helper()
	root := confinedRoot(t)
	act := func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }
	agent := &probingAgent{act: act, match: "--disable-tool-groups"}
	req := request(root, agent)
	req.Agent, req.AllowAgentTooling = name, true
	req.Environ = append(req.Environ, have)
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("%s refused: %v", name, ref)
	}
	return toolingOptIn{agent: agent, warnings: resp.Warnings}
}

// optInRun reviews as name, a shipped row or the settings-defined "local".
func optInRun(t *testing.T, name string, shell, printOnly bool) (*core.RefusalError, *probingAgent) {
	t.Helper()
	root := confinedRoot(t)
	act := func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }
	agent := &probingAgent{act: act, match: "--disable-tool-groups"}
	req := request(root, agent)
	req.Agent, req.AllowShell, req.Print = name, shell, printOnly
	_, ref := WithAgents(t.Context(), req, []config.PersonalAgent{operatorDef("local")})
	return ref, agent
}

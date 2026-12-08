package config

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestParsePersonalAgents pins the operator-defined agent shape: the binary is
// required, args defaults to empty, the other fields are optional strings, and
// the definitions are returned in name order for stable discovery.
func TestParsePersonalAgents(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "min")
	give := settingsJSON(t, map[string]any{
		"agents": map[string]any{
			"z-local": map[string]any{
				"binary": "local-agent", "args": []string{"exec", "-q"},
				"prompt_flag": "-p", "model_flag": "-m",
				"install":    "brew install local-agent",
				"probe_args": []string{"ask", "--help"}, "probe_match": "ask",
				"state_locations": []string{".local-agent", ".local-agent.json*"},
			},
			"a-min": map[string]any{"binary": binary},
		},
	})
	got, ref := ParsePersonal(give)
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if len(got.Agents) != 2 {
		t.Fatalf("agents = %+v, want two rows", got.Agents)
	}
	assertMinimalAgent(t, &got.Agents[0], binary)
	assertFullAgent(t, &got.Agents[1])
}

// settingsJSON marshals a fixture so absolute paths carry the OS separator
// without hand-escaping backslashes in a JSON literal.
func settingsJSON(t *testing.T, doc any) []byte {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertMinimalAgent(t *testing.T, row *PersonalAgent, binary string) {
	t.Helper()
	if row.Name != "a-min" || row.Binary != binary ||
		len(row.Args) != 0 || row.PromptFlag != "" || row.ModelFlag != "" {
		t.Errorf("row = %+v, want the defaults-filled minimal row with binary %q", row, binary)
	}
}

func assertFullAgent(t *testing.T, row *PersonalAgent) {
	t.Helper()
	if !slices.Equal(row.StatePaths, []string{".local-agent", ".local-agent.json*"}) {
		t.Errorf("state paths = %q, want the declared two", row.StatePaths)
	}
	if row.Name != "z-local" || row.Binary != "local-agent" ||
		!slices.Equal(row.Args, []string{"exec", "-q"}) ||
		row.PromptFlag != "-p" || row.ModelFlag != "-m" ||
		row.Install != "brew install local-agent" ||
		!slices.Equal(row.ProbeArgs, []string{"ask", "--help"}) || row.ProbeMatch != "ask" {
		t.Errorf("row = %+v, want every field read verbatim", row)
	}
}

// TestPersonalAgentsRefusals pins every closed-shape rule. Each refusal names
// the prefs key and the offending field, and reuses bad-settings so the CLI
// renders it with the settings remediation.
func TestPersonalAgentsRefusals(t *testing.T) {
	tests := []struct {
		name   string
		want   string
		detail string
		give   []byte
	}{
		{
			name: "unknown agent key",
			give: []byte(`{"agents":{"local":{"binary":"local","promt_flag":"-p"}}}`),
			want: "$.agents.local.promt_flag",
		},
		{
			name: "empty binary",
			give: []byte(`{"agents":{"local":{"binary":"  "}}}`),
			want: "$.agents.local.binary",
		},
		{
			name: "missing binary",
			give: []byte(`{"agents":{"local":{"install":"brew install local"}}}`),
			want: "$.agents.local.binary",
		},
		{
			name: "relative binary with a separator",
			give: settingsJSON(t, map[string]any{"agents": map[string]any{
				"local": map[string]any{"binary": filepath.Join("bin", "x")},
			}}),
			want: "$.agents.local.binary",
		},
		{
			name: "built-in collision",
			give: []byte(`{"agents":{"claude":{"binary":"other"}}}`),
			want: "$.agents.claude",
		},
		{
			name: "uppercase name",
			give: []byte(`{"agents":{"Local":{"binary":"local"}}}`),
			want: "$.agents.Local",
		},
		{
			name: "leading dash name",
			give: []byte(`{"agents":{"-local":{"binary":"local"}}}`),
			want: "$.agents.-local",
		},
		{
			name: "empty name",
			give: []byte(`{"agents":{"":{"binary":"local"}}}`),
			want: "$.agents.",
		},
		{
			name: "a shell posture other than none",
			give: []byte(`{"agents":{"local":{"binary":"local","shell":"confined"}}}`),
			want: "$.agents.local.shell",
		},
		{
			name: "a shell posture that is not a string",
			give: []byte(`{"agents":{"local":{"binary":"local","shell":false}}}`),
			want: "$.agents.local.shell",
		},
		{
			name: "wrong agents shape",
			give: []byte(`{"agents":[]}`),
			want: "$.agents",
		},
		{
			name: "wrong binary type",
			give: []byte(`{"agents":{"local":{"binary":3}}}`),
			want: "$.agents.local.binary",
		},
		{
			name: "wrong args type",
			give: []byte(`{"agents":{"local":{"binary":"local","args":"exec"}}}`),
			want: "$.agents.local.args",
		},
		{
			name: "wrong optional string type",
			give: []byte(`{"agents":{"local":{"binary":"local","prompt_flag":true}}}`),
			want: "$.agents.local.prompt_flag",
		},
		{
			name: "probe args need an array of strings",
			give: []byte(`{"agents":{"local":{"binary":"local","probe_args":"ask"}}}`),
			want: "$.agents.local.probe_args",
		},
		{
			name:   "empty probe args",
			give:   []byte(`{"agents":{"local":{"binary":"local","probe_args":[],"probe_match":"ask"}}}`),
			want:   "$.agents.local.probe_args",
			detail: "want at least one argument",
		},
		{
			name: "probe args element is a string",
			give: []byte(`{"agents":{"local":{"binary":"local","probe_args":[3]}}}`),
			want: "$.agents.local.probe_args[0]",
		},
		{
			name: "probe args need a match",
			give: []byte(`{"agents":{"local":{"binary":"local","probe_args":["ask"]}}}`),
			want: "$.agents.local.probe_match",
		},
		{
			name: "wrong probe match type",
			give: []byte(`{"agents":{"local":{"binary":"local","probe_match":true}}}`),
			want: "$.agents.local.probe_match",
		},
		{
			name:   "absolute state path",
			give:   []byte(`{"agents":{"local":{"binary":"local","state_locations":[".local-agent","/etc"]}}}`),
			want:   "$.agents.local.state_locations[1]",
			detail: "must be relative to HOME",
		},
		{
			name:   "state path leaving HOME",
			give:   []byte(`{"agents":{"local":{"binary":"local","state_locations":["../other"]}}}`),
			want:   "$.agents.local.state_locations[0]",
			detail: "must be a clean path below HOME",
		},
		{
			name:   "state path naming HOME",
			give:   []byte(`{"agents":{"local":{"binary":"local","state_locations":["*"]}}}`),
			want:   "$.agents.local.state_locations[0]",
			detail: "names HOME itself",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { assertAgentRefusal(t, tc.give, tc.want, tc.detail) })
	}
}

func assertAgentRefusal(t *testing.T, give []byte, want, detail string) {
	t.Helper()
	_, ref := ParsePersonal(give)
	if ref == nil || ref.Code != "bad-settings" {
		t.Fatalf("refusal = %+v, want bad-settings", ref)
	}
	if !strings.Contains(ref.Message, want) {
		t.Errorf("message = %q, want it to name %q", ref.Message, want)
	}
	if detail != "" && !strings.Contains(ref.Message, detail) {
		t.Errorf("message = %q, want it to say %q", ref.Message, detail)
	}
}

// TestAgentDeclaresNoShell pins the one declaration your settings can make
// about a model's shell, and that leaving it out declares nothing.
func TestAgentDeclaresNoShell(t *testing.T) {
	settings, ref := ParsePersonal([]byte(
		`{"agents":{"bare":{"binary":"a"},"quiet":{"binary":"b","shell":"none"}}}`))
	if ref != nil {
		t.Fatalf("refused: %v", ref)
	}
	if got := []string{settings.Agents[0].Shell, settings.Agents[1].Shell}; !slices.Equal(got, []string{"", "none"}) {
		t.Errorf("shell declarations = %q", got)
	}
}

// TestAgentsArePrefsOnly pins the boundary: the same key in a repository
// configuration refuses as an unknown field, so a PR cannot define an agent.
func TestAgentsArePrefsOnly(t *testing.T) {
	_, ref := Parse([]byte(`{"schema_version":"1","agents":{"local":{"binary":"local"}}}`))
	if ref == nil || ref.Code != CodeBadConfig {
		t.Fatalf("repo config refusal = %+v, want bad-config", ref)
	}
	if !strings.Contains(ref.Message, "agents") {
		t.Errorf("message = %q, want it to name the agents key", ref.Message)
	}
}

// TestAgentDiagnosticsPreferLexicalName pins the first refusal when more than
// one agent row is malformed. Map iteration order must never decide the path.
func TestAgentDiagnosticsPreferLexicalName(t *testing.T) {
	give := settingsJSON(t, map[string]any{"agents": map[string]any{
		"z": []any{}, "a": []any{},
	}})
	_, ref := ParsePersonal(give)
	if ref == nil || ref.Code != CodeBadSettings {
		t.Fatalf("refusal = %+v, want bad-settings", ref)
	}
	if !strings.Contains(ref.Message, "$.agents.a") {
		t.Errorf("message = %q, want the lexically first agent a", ref.Message)
	}
}

// TestAgentNamesAreNotCredentialKeys pins the boundary between a user-defined
// agent name and a field name. The name is data; fields still scan.
func TestAgentNamesAreNotCredentialKeys(t *testing.T) {
	for _, name := range []string{"token", "patchbot"} {
		t.Run(name, func(t *testing.T) { assertAgentNameAccepted(t, name) })
	}
}

func assertAgentNameAccepted(t *testing.T, name string) {
	t.Helper()
	give := settingsJSON(t, map[string]any{"agents": map[string]any{
		name: map[string]any{"binary": "local-agent"},
	}})
	got, ref := ParsePersonal(give)
	if ref != nil {
		t.Fatalf("ParsePersonal refused agent name %q: %v", name, ref)
	}
	if len(got.Agents) != 1 || got.Agents[0].Name != name {
		t.Errorf("agents = %+v, want the %q definition", got.Agents, name)
	}
}

func TestCredentialFieldInsideAgentStillRefuses(t *testing.T) {
	give := settingsJSON(t, map[string]any{"agents": map[string]any{
		"local": map[string]any{"binary": "local-agent", "token": "abc"},
	}})
	_, ref := ParsePersonal(give)
	if ref == nil || ref.Code != CodeBadCredentials {
		t.Fatalf("refusal = %+v, want bad-config-credentials", ref)
	}
	if !strings.Contains(ref.Message, "$.agents.local.token") {
		t.Errorf("message = %q, want the field inside the agent", ref.Message)
	}
}

package agentcatalog

import (
	"slices"
	"strings"
	"testing"
)

// TestModelConfigKeysAreTheSeededModelSettings pins the one row whose config
// overrides may pass without deciding its permissions, and the exact keys:
// the model, provider, and connection settings its review's config.toml copy
// keeps. A key added here reaches the agent beside its own sandbox, so no row
// gains one, and codex gains no key, without this list changing.
func TestModelConfigKeysAreTheSeededModelSettings(t *testing.T) {
	t.Parallel()
	want := []string{
		"model", "model_provider", "model_reasoning_effort", "model_reasoning_summary",
		"model_verbosity", "model_context_window", "model_max_output_tokens",
		"forced_login_method", "chatgpt_base_url",
		"model_providers.*.name", "model_providers.*.base_url", "model_providers.*.env_key",
		"model_providers.*.env_key_instructions", "model_providers.*.wire_api",
		"model_providers.*.query_params", "model_providers.*.http_headers",
		"model_providers.*.env_http_headers", "model_providers.*.request_max_retries",
		"model_providers.*.stream_max_retries", "model_providers.*.stream_idle_timeout_ms",
		"model_providers.*.requires_openai_auth",
	}
	if got := rowsWithModelConfig(); !slices.Equal(got, []string{"codex"}) {
		t.Errorf("rows whose overrides may pass = %q, want codex alone", got)
	}
	codex, _ := Lookup("codex")
	if got := codex.Launch.ModelConfigFlags; !slices.Equal(got, []string{"-c", "--config"}) {
		t.Errorf("codex config flags = %q", got)
	}
	if got := codex.Launch.ModelConfigKeys; !slices.Equal(got, want) {
		t.Errorf("codex model config keys = %q, want %q", got, want)
	}
	if got := codex.Launch.StateEphemeral[0].SeedKeys["config.toml"]; !slices.Equal(got, want) {
		t.Errorf("codex seeded config keys = %q, want %q", got, want)
	}
}

// rowsWithModelConfig names every row that lets any override pass.
func rowsWithModelConfig() []string {
	var names []string
	for _, agent := range All() {
		if l := agent.Launch; l != nil && len(l.ModelConfigFlags)+len(l.ModelConfigKeys) > 0 {
			names = append(names, agent.Name)
		}
	}
	return names
}

// sandboxWord is the part of a codex setting's name that marks it as holding
// or widening a launch, "" for none: its sandbox, approvals and permissions,
// tools and shell, MCP servers, hooks and notifications, feature switches,
// and the profiles and project trust that can set any of them. A word
// anywhere in the name counts, so a table, a dotted path, and a dotless key
// are all caught.
func sandboxWord(key string) string {
	words := []string{
		"sandbox", "writable", "approval", "permission", "tool", "shell", "mcp", "hook", "notify",
		"feature", "experimental", "profile", "project", "trust",
	}
	if i := slices.IndexFunc(words, func(w string) bool { return strings.Contains(key, w) }); i >= 0 {
		return words[i]
	}
	return ""
}

// TestModelConfigKeysReachNoSandboxSetting proves no allowed key names, or
// is a table or prefix of, a setting that holds or widens a codex launch.
func TestModelConfigKeysReachNoSandboxSetting(t *testing.T) {
	t.Parallel()
	codex, _ := Lookup("codex")
	for _, key := range codex.Launch.ModelConfigKeys {
		if word := sandboxWord(key); word != "" {
			t.Errorf("allowed key %q carries %q, the mark of a setting that holds or widens a launch", key, word)
		}
	}
}

// TestSandboxWordMarksEverySettingItGuards proves the guard above catches
// each family of setting it exists to keep out, and every setting verdict
// itself passes to hold codex in its snapshot.
func TestSandboxWordMarksEverySettingItGuards(t *testing.T) {
	t.Parallel()
	settings := []string{
		"sandbox_mode", "sandbox", "sandbox_permissions", "sandbox_workspace_write",
		"sandbox_workspace_write.writable_roots", "writable_roots", "approval_policy", "approvals_reviewer",
		"default_permissions", "permissions.x.network", "tools", "tools.web_search", "allow_login_shell",
		"shell_environment_policy.inherit", "mcp_servers", "mcp_servers.x.command", "hooks.session_start",
		"notify", "features.x", "experimental_instructions_file", "profile", "profiles.x.model",
		"projects.x.trust_level",
	}
	codex, _ := Lookup("codex")
	for _, arg := range codex.Launch.SnapshotWriteArgs {
		if key, _, ok := strings.Cut(arg, "="); ok {
			settings = append(settings, key)
		}
	}
	for _, key := range settings {
		if sandboxWord(key) == "" {
			t.Errorf("the guard passes %q", key)
		}
	}
}

// TestModelConfigKeysAreCopiedPerLookup proves a caller changing a looked-up
// row's keys or flags cannot widen the next lookup's.
func TestModelConfigKeysAreCopiedPerLookup(t *testing.T) {
	t.Parallel()
	first, _ := Lookup("codex")
	first.Launch.ModelConfigKeys[0] = "sandbox_mode"
	first.Launch.ModelConfigFlags[0] = "--profile"
	again, _ := Lookup("codex")
	if again.Launch.ModelConfigKeys[0] != "model" || again.Launch.ModelConfigFlags[0] != "-c" {
		t.Errorf("a lookup's change reached the catalog: %q %q",
			again.Launch.ModelConfigKeys[0], again.Launch.ModelConfigFlags[0])
	}
}

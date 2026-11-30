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

// TestModelConfigKeysReachNoSandboxSetting proves no allowed key names,
// contains, or sits under a setting verdict passes to hold codex in its
// snapshot, so no operator override can replace one.
func TestModelConfigKeysReachNoSandboxSetting(t *testing.T) {
	t.Parallel()
	codex, _ := Lookup("codex")
	own := []string{
		"sandbox_workspace_write.exclude_slash_tmp=true", "sandbox_workspace_write.writable_roots=[]",
	}
	for _, set := range own {
		if !slices.Contains(codex.Launch.SnapshotWriteArgs, set) {
			t.Fatalf("codex no longer passes %q: %q", set, codex.Launch.SnapshotWriteArgs)
		}
		table, _, _ := strings.Cut(set, ".")
		if i := slices.IndexFunc(codex.Launch.ModelConfigKeys, func(key string) bool {
			head, _, _ := strings.Cut(key, ".")
			return head == table
		}); i >= 0 {
			t.Errorf("allowed key %q reaches verdict's own %q", codex.Launch.ModelConfigKeys[i], set)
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

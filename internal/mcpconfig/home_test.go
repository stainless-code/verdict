package mcpconfig_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/mcpconfig"
)

func TestARelativeHomeNamesNoHostConfig(t *testing.T) {
	for _, agent := range []string{"windsurf", "codex"} {
		_, ref := mcpconfig.Run(&mcpconfig.Request{
			Agent: agent, Cwd: t.TempDir(), Env: map[string]string{"HOME": "rel"}, DryRun: true,
		})
		if ref == nil || ref.Code != "mcp-config-no-home" {
			t.Errorf("%s: refusal = %v, want mcp-config-no-home", agent, ref)
		}
	}
	if got := mcpconfig.CodexHome(map[string]string{"HOME": "rel"}); got != "" {
		t.Errorf("CodexHome = %q, want none", got)
	}
}

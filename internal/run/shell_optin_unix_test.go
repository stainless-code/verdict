//go:build unix

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// optInSource is a place something other than the flag might opt in from, and
// the refusal a run still gets with it there.
type optInSource struct{ name, settings, repo, code string }

// TestNothingButTheFlagOptsIntoAnAgentShell proves an environment variable,
// your settings, and the repository's configuration cannot start an agent
// whose model keeps a shell.
func TestNothingButTheFlagOptsIntoAnAgentShell(t *testing.T) {
	for _, tc := range []optInSource{
		{name: "the environment", code: "agent-has-shell"},
		{
			name: "your settings", code: "bad-config",
			settings: `{"review":{"allow_agent_shell":true}}`,
		},
		{
			name: "the repository's configuration", code: "agent-has-shell",
			repo: `{"schema_version":"1","allow_agent_shell":true,"review":{"allow_agent_shell":true}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) { assertNoOptInFrom(t, &tc) })
	}
}

// assertNoOptInFrom runs codex with the source planted, and fails if it starts.
func assertNoOptInFrom(t *testing.T, source *optInSource) {
	t.Helper()
	f := newFixture(t)
	argv := f.plantAs(t, "codex", "write")
	t.Setenv("VERDICT_ALLOW_AGENT_SHELL", "1")
	t.Setenv("VERDICT_AGENT_SHELL", "none")
	if source.settings != "" {
		writeSettings(t, source.settings)
	}
	if source.repo != "" {
		writeFile(t, filepath.Join(f.root, ".verdict", "config.json"), source.repo)
	}
	code, out, diag := runVerb(t, f, "--agent", "codex", "--json")
	if code == 0 || !strings.Contains(out, `"code": "`+source.code+`"`) {
		t.Fatalf("exit = %d, want %s: %s %s", code, source.code, out, diag)
	}
	if _, err := os.Stat(argv); !os.IsNotExist(err) {
		t.Error("codex was started")
	}
}

// writeSettings writes the operator's settings file for this test.
func writeSettings(t *testing.T, body string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "verdict")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "settings.json"), body)
}

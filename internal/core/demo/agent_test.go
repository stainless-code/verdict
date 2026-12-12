package democore

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

func fakeLookPath(installed ...string) func(string) (string, error) {
	set := make(map[string]bool, len(installed))
	for _, name := range installed {
		set[name] = true
	}
	return func(bin string) (string, error) {
		if set[bin] {
			return "/usr/local/bin/" + bin, nil
		}
		return "", fmt.Errorf("%s: not found", bin)
	}
}

func TestDetectAgentPreferenceOrder(t *testing.T) {
	t.Parallel()
	row, ok := detectAgent(fakeLookPath("qwen", "opencode"))
	if !ok {
		t.Fatal("detectAgent found nothing with two installed agents")
	}
	if row.Name != "opencode" {
		t.Errorf("detected %q, want opencode (preference order)", row.Name)
	}
	if row, ok = detectAgent(fakeLookPath("codex", "opencode")); !ok || row.Name != "opencode" {
		t.Errorf("detected %q (ok=%v), want opencode: codex would only refuse", row.Name, ok)
	}
	row, ok = detectAgent(fakeLookPath("pi", "qwen", "goose"))
	if !ok || row.Name != "pi" {
		t.Errorf("detected %q (ok=%v), want pi", row.Name, ok)
	}
}

func TestDetectAgentSkipsUnattributableRows(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"agy": false, "bob": false, "forge": false,
		"claude": true, "pi": true, "opencode": true,
	} {
		assertAutoRunnable(t, name, want)
	}
}

func assertAutoRunnable(t *testing.T, name string, want bool) {
	t.Helper()
	row, ok := agentcatalog.Lookup(name)
	if !ok {
		t.Fatalf("catalog row %q is missing", name)
	}
	if got := autoRunnable(row); got != want {
		t.Errorf("autoRunnable(%s) = %v, want %v", name, got, want)
	}
}

func TestCatalogSplitsIntoRunnableAndSkipped(t *testing.T) {
	t.Parallel()
	var skipped, runnable []string
	for _, row := range agentcatalog.All() {
		if row.Launch == nil {
			continue
		}
		if autoRunnable(row) {
			runnable = append(runnable, row.Name)
			continue
		}
		skipped = append(skipped, row.Name)
	}
	if len(skipped) == 0 || len(runnable) == 0 {
		t.Fatalf("catalog splits into %d skipped and %d runnable rows, want both non-empty",
			len(skipped), len(runnable))
	}
}

func TestDetectAgentSkipsAnUnrunnableOnlySet(t *testing.T) {
	t.Parallel()
	if _, ok := detectAgent(fakeLookPath("agy")); ok {
		t.Fatal("detectAgent picked the launch-warning row")
	}
}

func TestDetectAgentSkipsRowsNeedingAnOptIn(t *testing.T) {
	t.Parallel()
	if row, ok := detectAgent(fakeLookPath("cursor-agent", "copilot", "crush", "amp", "droid")); ok {
		t.Fatalf("detectAgent picked %s, whose review needs an opt-in", row.Name)
	}
	row, ok := detectAgent(fakeLookPath("cursor-agent", "qwen"))
	if !ok || row.Name != "qwen" {
		t.Fatalf("detectAgent = %q, %v; want qwen, preferred after cursor", row.Name, ok)
	}
}

func TestPreferenceNamesResolveInCatalog(t *testing.T) {
	t.Parallel()
	if len(agentPreference) == 0 {
		t.Fatal("the preference list is empty")
	}
	for _, name := range agentPreference {
		assertLaunchRow(t, name)
	}
	for _, name := range guideAgents {
		assertLaunchRow(t, name)
	}
}

func assertLaunchRow(t *testing.T, name string) {
	t.Helper()
	row, ok := agentcatalog.Lookup(name)
	if !ok || row.Launch == nil {
		t.Errorf("%q is not a launch row in the catalog", name)
	}
}

func TestNoAgentRefusalIsTwoLines(t *testing.T) {
	t.Parallel()
	ref := noAgentRefusal()
	if ref.Code != codeAgentMissing {
		t.Errorf("code = %q, want %q", ref.Code, codeAgentMissing)
	}
	lines := strings.Split(ref.Message, "\n")
	if len(lines) != 2 {
		t.Fatalf("message has %d lines, want 2: %q", len(lines), ref.Message)
	}
	if lines[0] != msgNoAgent {
		t.Errorf("line 1 = %q, want %q", lines[0], msgNoAgent)
	}
	want := "try: claude (`" + claudeInstall(t) + "`), opencode, pi, or qwen, or pass --agent <name>"
	if lines[1] != want {
		t.Errorf("line 2 = %q, want %q", lines[1], want)
	}
}

func claudeInstall(t *testing.T) string {
	t.Helper()
	row, ok := agentcatalog.Lookup("claude")
	if !ok || row.Launch == nil || row.Launch.Install == "" {
		t.Fatal("the claude catalog row carries no install command")
	}
	return row.Launch.Install
}

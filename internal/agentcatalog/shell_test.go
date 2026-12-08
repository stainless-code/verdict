package agentcatalog

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The launch rows by what a review leaves their model able to run. A new row
// fails the tests below until it is read and listed in one.
var (
	rowsWithoutAShell = []string{
		"bob", "claude", "codebuddy", "continue", "copilot", "droid", "grok", "kilo", "kode", "neovate",
		"opencode", "pi", "qwen", "vibe",
	}
	rowsWithAConfinedShell = []string{"codex"}
	rowsWithAShell         = []string{
		"adal", "agy", "amp", "auggie", "autohand", "cline", "codearts", "commandcode", "cortex", "crush", "cursor", "dcode",
		"devin", "dexto", "forge", "fx", "gemini", "goose", "hermes", "jazz", "junie", "kimchi", "kimi", "kiro",
		"mcode", "openclaw", "pa", "qoder", "qodercn", "rovodev", "zcode",
	}
)

// TestEveryLaunchRowDeclaresItsShell fails when a launchable row says nothing
// about what its model can run, cites nothing for it, or refuses when it
// should not.
func TestEveryLaunchRowDeclaresItsShell(t *testing.T) {
	t.Parallel()
	got := map[string][]string{}
	for _, row := range All() {
		if row.Launch == nil {
			continue
		}
		assertDeclaredShell(t, &row)
		got[row.Launch.Shell.Posture] = append(got[row.Launch.Shell.Posture], row.Name)
	}
	for posture, want := range map[string][]string{
		ShellNone: rowsWithoutAShell, ShellConfined: rowsWithAConfinedShell, ShellUnrestricted: rowsWithAShell,
	} {
		slices.Sort(got[posture])
		if !slices.Equal(got[posture], want) {
			t.Errorf("%s rows = %q, want %q", posture, got[posture], want)
		}
	}
}

// assertDeclaredShell holds one row's declaration to what it claims.
func assertDeclaredShell(t *testing.T, row *Agent) {
	t.Helper()
	shell := &row.Launch.Shell
	if !strings.HasPrefix(shell.Citation, "https://") {
		t.Errorf("%s declares nothing about its model's shell: read its docs or source and cite them", row.Name)
	}
	denied := shell.Posture == ShellNone
	if refuses := shell.Refusal() != ""; refuses == denied {
		t.Errorf("%s is %q and refuses = %v", row.Name, shell.Posture, refuses)
	}
	if denied && len(row.Launch.DiscoveryArgs) == 0 && shell.ConfigVar == "" {
		t.Errorf("%s says its model has no shell, and no review launch carries what denies it", row.Name)
	}
	if !wellFormedSettings(shell) {
		t.Errorf("%s names a settings variable without JSON settings for it, or the reverse: %+v", row.Name, shell)
	}
}

func wellFormedSettings(shell *Shell) bool {
	if shell.ConfigVar == "" {
		return shell.Config == ""
	}
	return json.Valid([]byte(shell.Config))
}

// TestAnUndeclaredShellRefuses proves the zero declaration fails closed.
func TestAnUndeclaredShellRefuses(t *testing.T) {
	t.Parallel()
	var undeclared Shell
	if undeclared.Refusal() == "" {
		t.Error("a row that says nothing about its shell reviews without the opt-in")
	}
}

// TestSettingsDenialOwnsTheAgentChoice proves the operator cannot pick
// another agent than the one the denial is written on, or another server than
// the process that reads it.
func TestSettingsDenialOwnsTheAgentChoice(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	for _, row := range All() {
		if row.Launch != nil && row.Launch.Shell.ConfigVar != "" {
			got[row.Name] = strings.Join(row.Launch.DiscoveryOwnedFlags, " ")
		}
	}
	if want := map[string]string{"kilo": "--agent --attach", "opencode": "--agent --server"}; !maps.Equal(got, want) {
		t.Errorf("owned flags = %q, want %q", got, want)
	}
}

// TestSettingsDenialsAreData pins the settings that deny the shell where no
// flag does: an agent verdict names, so the operator's rules for another
// cannot answer for it.
func TestSettingsDenialsAreData(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]struct{ variable, denied string }{
		"opencode": {variable: "OPENCODE_CONFIG_CONTENT", denied: `{"bash":"deny","task":"deny"}`},
		"kilo": {
			variable: "KILO_CONFIG_CONTENT",
			denied:   `{"background_process":"deny","bash":"deny","task":"deny"}`,
		},
	} {
		row, _ := Lookup(name)
		shell := row.Launch.Shell
		config := `{"agent":{"verdict-review":{"mode":"primary","permission":` + want.denied +
			`}},"default_agent":"verdict-review"}`
		if shell.ConfigVar != want.variable || shell.Config != config {
			t.Errorf("%s sets %s=%s, want %s=%s", name, shell.ConfigVar, shell.Config, want.variable, config)
		}
	}
}

// TestOnlyAnOwnSandboxIsTurnedOff proves the flags that turn a CLI's own
// sandbox off belong to codex alone, which has one to turn off.
func TestOnlyAnOwnSandboxIsTurnedOff(t *testing.T) {
	t.Parallel()
	got := map[string]string{}
	for _, row := range All() {
		if row.Launch != nil && len(row.Launch.BoxedArgs) > 0 {
			got[row.Name] = row.Launch.Confinement + ": " + strings.Join(row.Launch.BoxedArgs, " ")
		}
	}
	want := map[string]string{"codex": OwnSandbox + ": --sandbox danger-full-access"}
	if !maps.Equal(got, want) {
		t.Errorf("rows that turn their own sandbox off = %q, want %q", got, want)
	}
}

// TestShellPostureIsDocumented holds the manual's and the security policy's
// tables to the catalog: one line per launch row, saying what the model can
// run and citing what the catalog cites.
func TestShellPostureIsDocumented(t *testing.T) {
	t.Parallel()
	_, section, ok := strings.Cut(reviewConfigSection(t), "#### What a review agent's model can run\n")
	if !ok {
		t.Fatal("the manual's Review configuration has no section on what a model can run")
	}
	assertManualPostures(t, section, "| none ", rowsWithoutAShell)
	assertManualPostures(t, section, "| confined ", rowsWithAConfinedShell)
	assertManualPostures(t, section, "| unrestricted ", rowsWithAShell)
	assertSecurityPostures(t)
}

func assertManualPostures(t *testing.T, section, outcome string, names []string) {
	t.Helper()
	for _, name := range names {
		row, _ := Lookup(name)
		line := lineStarting(section, "| `"+name+"` ")
		if !strings.Contains(line, outcome) {
			t.Errorf("manual line for %s = %q, want %q", name, line, outcome)
		}
		if missing := unlinked(line, row.Launch.Shell.Citation); len(missing) > 0 {
			t.Errorf("manual line for %s lacks its sources %q", name, missing)
		}
	}
}

func assertSecurityPostures(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "SECURITY.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Join(strings.Fields(string(raw)), " ")
	for said, names := range map[string][]string{
		"no shell: reviews":                    rowsWithoutAShell,
		"a confined shell: refuses":            rowsWithAConfinedShell,
		"a shell verdict cannot deny: refuses": rowsWithAShell,
	} {
		want := said + " | `" + strings.Join(names, "`, `") + "` |"
		if !strings.Contains(doc, want) {
			t.Errorf("SECURITY.md lacks %q", want)
		}
	}
}

package agentcatalog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The launch rows by what a review does about their tooling. A new row fails
// the tests below until it is read and listed in one.
var (
	toolingSwitched = []string{"claude", "kilo", "opencode", "qwen"}
	toolingNone     = []string{
		"cline", "codex", "continue", "dcode", "dexto", "forge", "gemini", "goose", "jazz", "kimi", "kiro", "kode",
		"mcode", "neovate", "pi", "vibe", "zcode",
	}
	toolingUnstoppable = []string{"autohand", "copilot", "crush", "grok", "hermes", "kimchi", "openclaw"}
	toolingUnknown     = []string{
		"adal", "agy", "amp", "auggie", "bob", "codearts", "codebuddy", "commandcode", "cortex", "cursor", "devin",
		"droid", "fx", "junie", "pa", "qoder", "qodercn", "rovodev",
	}
)

// TestEveryLaunchRowDeclaresItsTooling fails when a launchable row says
// nothing about the tooling it starts, or when what it says does not add up.
func TestEveryLaunchRowDeclaresItsTooling(t *testing.T) {
	t.Parallel()
	got := map[string][]string{}
	for _, row := range All() {
		if row.Launch == nil {
			continue
		}
		tooling := &row.Launch.Tooling
		if !strings.HasPrefix(tooling.Citation, "https://") {
			t.Errorf("%s declares nothing about its tooling: read its docs or source and cite them", row.Name)
			continue
		}
		assertSwitchesAddUp(t, row.Name, row.Launch)
		kind := toolingKind(t, row.Name, tooling)
		got[kind] = append(got[kind], row.Name)
	}
	assertRowsByKind(t, got)
}

func assertRowsByKind(t *testing.T, got map[string][]string) {
	t.Helper()
	for kind, want := range map[string][]string{
		"switched": toolingSwitched, "none": toolingNone, "unstoppable": toolingUnstoppable, "unknown": toolingUnknown,
	} {
		slices.Sort(got[kind])
		if !slices.Equal(got[kind], want) {
			t.Errorf("%s rows = %q, want %q", kind, got[kind], want)
		}
	}
}

// toolingKind names a declaration's one kind, and checks that it refuses
// exactly when that kind should.
func toolingKind(t *testing.T, name string, tooling *Tooling) string {
	t.Helper()
	said := []string{tooling.Off, tooling.Runs, tooling.Unverified}
	kind, count := "none", 0
	for i, text := range said {
		if text != "" {
			kind, count = []string{"switched", "unstoppable", "unknown"}[i], count+1
		}
	}
	if count > 1 {
		t.Errorf("%s declares %q at once", name, said)
	}
	if refuses := tooling.Refusal() != ""; refuses != (tooling.Runs != "" || tooling.Unverified != "") {
		t.Errorf("%s is %s and refuses = %v", name, kind, refuses)
	}
	return kind
}

// assertSwitchesAddUp checks that a row names a switch exactly when it says
// what the switch turns off, and that a review launch carries its flags.
func assertSwitchesAddUp(t *testing.T, name string, launch *Launch) {
	t.Helper()
	tooling := &launch.Tooling
	switches := len(tooling.Env) > 0 || tooling.ConfigVar != "" || len(tooling.Args) > 0
	if switches != (tooling.Off != "") || (tooling.ConfigVar != "") != (len(tooling.ConfigFalse) > 0) {
		t.Errorf("%s names a switch without what it turns off, or the reverse: %+v", name, tooling)
	}
	for _, arg := range tooling.Args {
		if !slices.Contains(launch.DiscoveryArgs, arg) && !slices.Contains(launch.ReviewWriteArgs, arg) {
			t.Errorf("%s says %q turns tooling off, and no review launch carries it", name, arg)
		}
	}
}

// TestToolingSwitches pins each switch as data.
func TestToolingSwitches(t *testing.T) {
	t.Parallel()
	want := map[string][]string{
		"claude": {
			"--disallowedTools=Bash,PowerShell,LSP", "--allowedTools=Edit({review-dir}/**/*.json)",
		},
		"kilo":     {"KILO_CONFIG_CONTENT: formatter lsp"},
		"opencode": {"OPENCODE_CONFIG_CONTENT: formatter lsp"},
		"qwen":     {"QWEN_CODE_DISABLE_LSP=1"},
	}
	for _, row := range All() {
		if row.Launch == nil {
			continue
		}
		tooling := row.Launch.Tooling
		got := slices.Concat(tooling.Args, tooling.Env)
		if tooling.ConfigVar != "" {
			got = append(got, tooling.ConfigVar+": "+strings.Join(tooling.ConfigFalse, " "))
		}
		if !slices.Equal(got, want[row.Name]) {
			t.Errorf("%s switches = %q, want %q", row.Name, got, want[row.Name])
		}
	}
}

// TestToolingIsIndependentData proves a caller cannot change the catalog
// through a row's switches.
func TestToolingIsIndependentData(t *testing.T) {
	t.Parallel()
	for _, name := range toolingSwitched {
		row, _ := Lookup(name)
		scribble(&row.Launch.Tooling)
		again, _ := Lookup(name)
		fresh := again.Launch.Tooling
		if slices.Contains(slices.Concat(fresh.Env, fresh.ConfigFalse, fresh.Args), "changed") {
			t.Errorf("%s: a caller's change reached the catalog", name)
		}
	}
}

// scribble overwrites the first entry of each of a declaration's lists.
func scribble(tooling *Tooling) {
	for _, list := range [][]string{tooling.Env, tooling.ConfigFalse, tooling.Args} {
		if len(list) > 0 {
			list[0] = "changed"
		}
	}
}

// TestToolingIsDocumented holds the manual's and the security policy's tables
// to the catalog: one line per launch row, saying what a review does and
// citing what the catalog cites.
func TestToolingIsDocumented(t *testing.T) {
	t.Parallel()
	manual := reviewConfigSection(t)
	_, section, ok := strings.Cut(manual, "#### Tooling an agent starts by itself\n")
	if !ok {
		t.Fatal("the manual's Review configuration has no tooling section")
	}
	assertManualRows(t, section, "| sets ", toolingSwitched)
	assertManualRows(t, section, "| launches ", toolingNone)
	assertManualRows(t, section, "| refuses: no switch ", toolingUnstoppable)
	assertManualRows(t, section, "| refuses ", toolingUnknown)
	assertSecurityLists(t)
}

// assertManualRows requires each named row's line to say outcome and to link
// every source the catalog cites for it.
func assertManualRows(t *testing.T, section, outcome string, names []string) {
	t.Helper()
	for _, name := range names {
		row, _ := Lookup(name)
		line := lineStarting(section, "| `"+name+"` ")
		if !strings.Contains(line, outcome) {
			t.Errorf("manual line for %s = %q, want %q", name, line, outcome)
		}
		if missing := unlinked(line, row.Launch.Tooling.Citation); len(missing) > 0 {
			t.Errorf("manual line for %s lacks its sources %q", name, missing)
		}
	}
}

// unlinked is the cited sources the line does not link.
func unlinked(line, citation string) []string {
	return slices.DeleteFunc(strings.Split(citation, " ; "), func(url string) bool {
		return strings.Contains(line, "]("+url+")")
	})
}

// lineStarting is the first line of doc with the prefix, "" without one.
func lineStarting(doc, prefix string) string {
	for line := range strings.SplitSeq(doc, "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// assertSecurityLists holds the security policy's table to the same lists.
func assertSecurityLists(t *testing.T) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "SECURITY.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Join(strings.Fields(string(raw)), " ")
	for said, names := range map[string][]string{
		"sets the agent's switch":            toolingSwitched,
		"launches: starts nothing by itself": toolingNone,
		"refuses: no switch turns it off":    toolingUnstoppable,
		"refuses: closed source, unverified": toolingUnknown,
	} {
		want := said + " | `" + strings.Join(names, "`, `") + "` |"
		if !strings.Contains(doc, want) {
			t.Errorf("SECURITY.md lacks %q", want)
		}
	}
}

// TestServerContractIsIndependentData proves a caller cannot change a row's
// server contract through what All hands out: the struct and its slices are
// copies.
func TestServerContractIsIndependentData(t *testing.T) {
	t.Parallel()
	for _, row := range All() {
		scribbleServer(row.Launch)
	}
	for _, row := range All() {
		if srv := serverOf(row.Launch); srv != nil && changedServer(srv) {
			t.Errorf("%s: a caller's change reached the catalog: %+v", row.Name, *srv)
		}
	}
}

// serverOf is a launch's server contract, nil for none.
func serverOf(l *Launch) *ServerAttach {
	if l == nil {
		return nil
	}
	return l.Server
}

// scribbleServer changes every field of a launch's server contract a caller
// could reach.
func scribbleServer(l *Launch) {
	if srv := serverOf(l); srv != nil {
		srv.Serve[0], srv.OwnedFlags[0], srv.Flag = "changed", "changed", "changed"
	}
}

// changedServer reports whether scribbleServer's change is visible in srv.
func changedServer(srv *ServerAttach) bool {
	return srv.Serve[0] == "changed" || srv.OwnedFlags[0] == "changed" || srv.Flag == "changed"
}

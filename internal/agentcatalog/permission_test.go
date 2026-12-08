package agentcatalog

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// keyEnvName is the env-var shape a workflow can render as both an env key and
// a secrets lookup.
var keyEnvName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// TestKeyEnvDeclaresItsCitation keeps the generated workflow's key wiring on
// the catalog: a row that names a key variable must cite the doc that says so,
// and the name must be renderable as a YAML env entry.
func TestKeyEnvDeclaresItsCitation(t *testing.T) {
	declared := 0
	for _, agent := range All() {
		if agent.Launch == nil || agent.Launch.KeyEnv == "" {
			continue
		}
		declared++
		checkKeyEnv(t, agent.Name, agent.Launch)
	}
	if declared != 2 {
		t.Fatalf("rows declaring a key env = %d; want the two documented ones (claude, codex)", declared)
	}
}

// checkKeyEnv pins one row's key variable to its citation and env shape.
func checkKeyEnv(t *testing.T, name string, launch *Launch) {
	t.Helper()
	if launch.KeyEnvCitation == "" {
		t.Errorf("%s declares KeyEnv %q without a citation", name, launch.KeyEnv)
	}
	if !keyEnvName.MatchString(launch.KeyEnv) {
		t.Errorf("%s declares KeyEnv %q; want an env name like ANTHROPIC_API_KEY", name, launch.KeyEnv)
	}
}

func TestPermissionHintsMatchManual(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"codex", "claude", "agy"} {
		checkManualPermission(t, string(raw), name)
	}
}

func manualLaunchRow(manual, name, citation string) string {
	for candidate := range strings.SplitSeq(manual, "\n") {
		if strings.HasPrefix(candidate, "| `"+name+"`") && strings.Contains(candidate, citation) {
			return candidate
		}
	}
	return ""
}

func checkManualPermission(t *testing.T, manual, name string) {
	t.Helper()
	row, ok := Lookup(name)
	if !ok || row.Launch == nil {
		t.Fatal(name)
	}
	hint := row.Launch.PermissionHint
	if hint == "" || row.Launch.PermissionCitation == "" {
		t.Fatalf("missing permission data for %s", name)
	}
	line := manualLaunchRow(manual, name, row.Launch.Citation)
	if !strings.Contains(line, "`"+hint+"`") || !strings.Contains(line, row.Launch.PermissionCitation) {
		t.Fatalf("%s permission data absent from manual row: %s", name, line)
	}
}

func TestResumeOptionsCiteAgentDocs(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual.md"))
	if err != nil {
		t.Fatal(err)
	}
	declared := 0
	for _, agent := range All() {
		if agent.Launch != nil && len(agent.Launch.ResumeArgs) > 0 {
			declared++
			checkManualResume(t, string(raw), agent)
		}
	}
	if declared != 4 {
		t.Fatalf("rows declaring continuation options = %d", declared)
	}
}

func checkManualResume(t *testing.T, manual string, agent Agent) {
	t.Helper()
	line := manualLaunchRow(manual, agent.Name, agent.Launch.Citation)
	if agent.Launch.ResumeCitation == "" || !strings.Contains(line, agent.Launch.ResumeCitation) {
		t.Fatalf("%s declares continuation options without a cited row: %q", agent.Name, line)
	}
}

// discoveryRow is the literal a restricted row must declare: the exact flags
// the child receives, the doc that spells them, and the operator spellings
// that suppress them instead of duplicating them.
type discoveryRow struct {
	args      []string
	citation  string
	overrides []string
	// owned are the spellings of the denial's own flag verdict owns.
	owned []string
}

// TestDiscoveryRestrictionsCiteAgentDocs pins the discovery-phase tool
// restrictions: only rows whose own CLI documents the exact spelling carry one,
// every one of them cites that doc, names the operator spellings that decide
// the same question, and appears in the manual's discovery table. The literals
// are the expectation — a fabricated or re-spelled flag has to change this
// table first.
func TestDiscoveryRestrictionsCiteAgentDocs(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]discoveryRow{
		"bob": {
			args:     []string{"--disable-tool-groups", "execute,mcp"},
			citation: docBobShell,
			owned:    []string{"--disable-tool-groups"},
		},
		"claude": {
			args:      []string{"--disallowedTools=Bash,PowerShell,LSP"},
			citation:  docClaudeCLI,
			overrides: []string{"--tools"},
		},
		"pi": {
			args:     []string{"--exclude-tools", "bash,powershell"},
			citation: docPiCLI,
			owned:    []string{"--exclude-tools", "-xt"},
			overrides: []string{
				"--tools", "-t", "--no-builtin-tools", "-nbt", "--no-tools", "-nt",
			},
		},
	}
	// An allowlist or a denial of a CLI's own, one row each: args, citation,
	// owned flags.
	for name, row := range map[string][3]string{
		"auggie": {
			"--tools read,edit,write,grep,find,ls --no-extensions",
			"https://docs.augmentcode.com/cli/reference.md", "--tools --no-extensions --extension -e",
		},
		"autohand": {
			"--disallowed-tools run_command",
			"https://github.com/autohandai/code-cli/blob/main/src/index.ts", "--disallowed-tools",
		},
		"codebuddy": {"--tools=Read,Glob,Grep,Edit,Write", "https://www.codebuddy.ai/docs/cli/cli-reference", "--tools"},
		"continue": {
			"--exclude Bash", "https://github.com/continuedev/continue/tree/main/extensions/cli/src",
			"--exclude --auto --beta-subagent-tool",
		},
		"copilot": {
			"--available-tools=view,create,edit,apply_patch,grep,glob",
			"https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-command-reference",
			"--available-tools",
		},
		"cortex": {
			"--disallowed-tools Bash",
			"https://docs.snowflake.com/en/user-guide/cortex-code/cli-reference", "--disallowed-tools",
		},
		"droid": {
			"--only-tools=Read,LS,Grep,Glob,Create,Edit",
			"https://docs.factory.com/droid-cli/cli-reference.md", "--only-tools --add-tools",
		},
		"grok": {"--deny=Bash --disallowed-tools=Agent", "https://github.com/xai-org/grok-build/blob/main/crates/codegen/" +
			"xai-grok-tools/src/permission_access.rs", "--deny --disallowed-tools"},
		"kimchi": {"--deny-tool bash", "https://docs.kimchi.dev/docs/coding-headless.md", "--deny-tool"},
		"kode": {"--tools=Read,Glob,Grep,Edit,Write", "https://github.com/shareAI-lab/Kode-CLI/blob/main/" +
			"apps/cli/src/entrypoints/cli/print/runPrintMode.ts", "--tools"},
		"neovate": {
			`--tools={"bash":false,"bash_output":false,"kill_bash":false}`,
			"https://github.com/neovateai/neovate-code/blob/master/src/tool.ts", "--tools",
		},
		"openclaw": {
			`--config-override {"tools":{"deny":["exec"]}}`,
			"https://github.com/openclaw/openclaw/blob/main/docs/cli/agent.md", "--config-override",
		},
		"qwen": {
			"--exclude-tools=run_shell_command,monitor --input-format=text",
			"https://github.com/QwenLM/qwen-code/blob/main/packages/cli/src/config/config.ts", "--exclude-tools",
		},
		"vibe": {
			"--enabled-tools=read_file --enabled-tools=grep --enabled-tools=write_file --enabled-tools=edit",
			"https://github.com/mistralai/mistral-vibe/blob/main/docs/programmatic-mode.md", "--enabled-tools",
		},
		"zcode": {
			"--disallowed-tools Bash",
			"https://github.com/zai-org/ZCode/blob/main/apps/zcode-cli/docs/usage/02-cli-reference.md",
			"--disallowed-tools --disallowedTools",
		},
	} {
		want[name] = discoveryRow{args: strings.Fields(row[0]), citation: row[1], owned: strings.Fields(row[2])}
	}
	declared := 0
	for _, agent := range All() {
		if agent.Launch == nil || len(agent.Launch.DiscoveryArgs) == 0 {
			continue
		}
		declared++
		row := want[agent.Name]
		checkDiscoveryRow(t, string(raw), agent, &row)
	}
	if declared != len(want) {
		t.Fatalf("rows declaring a discovery restriction = %d; want the %d documented ones", declared, len(want))
	}
}

// checkDiscoveryRow pins one row's discovery restriction to its citation and to
// the manual table that documents it.
func checkDiscoveryRow(t *testing.T, manual string, agent Agent, want *discoveryRow) {
	t.Helper()
	launch := agent.Launch
	if !slices.Equal(launch.DiscoveryArgs, want.args) {
		t.Errorf("%s discovery args = %q, want %q", agent.Name, launch.DiscoveryArgs, want.args)
	}
	if launch.DiscoveryCitation != want.citation {
		t.Errorf("%s discovery citation = %q, want %q", agent.Name, launch.DiscoveryCitation, want.citation)
	}
	if !slices.Equal(launch.DiscoveryOverrideFlags, want.overrides) {
		t.Errorf("%s discovery override flags = %q, want %q", agent.Name, launch.DiscoveryOverrideFlags, want.overrides)
	}
	if !slices.Equal(launch.DiscoveryOwnedFlags, want.owned) {
		t.Errorf("%s discovery owned flags = %q, want %q", agent.Name, launch.DiscoveryOwnedFlags, want.owned)
	}
	checkDiscoveryManualRow(t, manual, agent)
}

// checkDiscoveryManualRow proves the manual's discovery table names the row
// with the exact flags and the cited source, so an operator reads the same
// words the launcher emits.
func checkDiscoveryManualRow(t *testing.T, manual string, agent Agent) {
	t.Helper()
	row := ""
	for candidate := range strings.SplitSeq(manual, "\n") {
		if strings.HasPrefix(candidate, "| `"+agent.Name+"`") &&
			strings.Contains(candidate, "`"+strings.Join(agent.Launch.DiscoveryArgs, " ")+"`") {
			row = candidate
			break
		}
	}
	if row == "" {
		t.Fatalf("%s discovery flags absent from the manual: want a row carrying %q",
			agent.Name, strings.Join(agent.Launch.DiscoveryArgs, " "))
	}
	if !strings.Contains(row, agent.Launch.DiscoveryCitation) {
		t.Fatalf("%s discovery row cites no source: %s", agent.Name, row)
	}
}

// TestGrantsAreScopedAndCited pins the grants verdict adds on its own: the
// loop's fix-phase edit grant, run's review-write grant, and the
// working-directory grant a review launch carries inside its snapshot.
// Exactly the rows whose docs name such a flag carry one, each cites its doc,
// and no grant is an approval or sandbox bypass — agy's documented hint is
// one, so it must never be reused as a grant.
func TestGrantsAreScopedAndCited(t *testing.T) {
	t.Parallel()
	edit, review, snapshot := map[string][]string{}, map[string][]string{}, map[string][]string{}
	for _, agent := range All() {
		l := agent.Launch
		if l == nil {
			continue
		}
		assertNoBypass(t, agent.Name, slices.Concat(l.EditArgs, l.ReviewWriteArgs, l.SnapshotWriteArgs))
		collectGrant(t, edit, agent.Name, "EditArgs", l.EditArgs, l.EditCitation)
		collectGrant(t, review, agent.Name, "ReviewWriteArgs", l.ReviewWriteArgs, l.ReviewWriteCitation)
		collectGrant(t, snapshot, agent.Name, "SnapshotWriteArgs", l.SnapshotWriteArgs, l.SnapshotWriteCitation)
	}
	if want := map[string][]string{
		"codex": {
			"--sandbox", "workspace-write", "-c", "sandbox_workspace_write.exclude_slash_tmp=true",
			"-c", "sandbox_workspace_write.writable_roots=[]",
		},
	}; !maps.EqualFunc(snapshot, want, slices.Equal) {
		t.Errorf("SnapshotWriteArgs rows = %v, want %v", snapshot, want)
	}
	wantEdit := map[string][]string{
		"claude": {"--permission-mode", "acceptEdits", "--disallowedTools=Bash,PowerShell"},
		"codex":  {"--sandbox", "workspace-write"},
	}
	wantReview := map[string][]string{"claude": {"--allowedTools=Edit({review-dir}/**/*.json)"}}
	if !maps.EqualFunc(edit, wantEdit, slices.Equal) {
		t.Errorf("EditArgs rows = %v, want %v", edit, wantEdit)
	}
	if !maps.EqualFunc(review, wantReview, slices.Equal) {
		t.Errorf("ReviewWriteArgs rows = %v, want %v", review, wantReview)
	}
}

// bypassWords are the spellings of an approval or sandbox bypass; no grant may
// carry one.
var bypassWords = []string{"dangerous", "skip-permissions", "yolo", "bypass", "danger-full-access", "full-auto", "allow-all"}

// bypassModes are permission-mode values that approve without asking; a
// grant may name a mode, never one of these.
var bypassModes = []string{"auto", "dontask", "bypasspermissions"}

// assertNoBypass fails on a grant argument that spells a bypass, as a flag
// or as the mode a --permission-mode grant selects.
func assertNoBypass(t *testing.T, name string, args []string) {
	t.Helper()
	if mode := permissionMode(args); slices.Contains(bypassModes, strings.ToLower(mode)) {
		t.Errorf("%s grants --permission-mode %s, a bypass", name, mode)
	}
	for _, arg := range args {
		for _, word := range bypassWords {
			if strings.Contains(strings.ToLower(arg), word) {
				t.Errorf("%s grants %q, a bypass (%s)", name, arg, word)
			}
		}
	}
}

// permissionMode is the mode a --permission-mode argument selects, in either
// spelling, "" when none does.
func permissionMode(args []string) string {
	for i, arg := range args {
		flag, value, inline := strings.Cut(arg, "=")
		switch {
		case flag != "--permission-mode":
		case inline:
			return value
		case i+1 < len(args):
			return args[i+1]
		}
	}
	return ""
}

// collectGrant records one row's grant and fails when it cites no doc.
func collectGrant(t *testing.T, into map[string][]string, name, field string, args []string, citation string) {
	t.Helper()
	if len(args) == 0 {
		return
	}
	into[name] = args
	if citation == "" {
		t.Errorf("%s declares %s without a citation", name, field)
	}
}

// TestModelFlagAliasesAreCited pins the model aliases the loop's `--`
// allowlist accepts: exactly the documented ones, each row citing its doc.
func TestModelFlagAliasesAreCited(t *testing.T) {
	t.Parallel()
	got := map[string][]string{}
	for _, agent := range All() {
		if agent.Launch == nil || len(agent.Launch.ModelFlagAliases) == 0 {
			continue
		}
		got[agent.Name] = agent.Launch.ModelFlagAliases
		if agent.Launch.ModelAliasCitation == "" {
			t.Errorf("%s declares ModelFlagAliases without a citation", agent.Name)
		}
	}
	if want := map[string][]string{"codex": {"-m"}}; !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("model aliases = %v, want %v", got, want)
	}
}

// TestReviewArgsAreScopedAndCited pins the flags every review launch carries
// whatever --allow-shell says, and the flags a review launch owns: exactly
// the rows whose docs name them, each citing its doc.
func TestReviewArgsAreScopedAndCited(t *testing.T) {
	t.Parallel()
	args, owned := map[string][]string{}, map[string][]string{}
	for _, agent := range All() {
		l := agent.Launch
		if l == nil {
			continue
		}
		collectGrant(t, args, agent.Name, "ReviewArgs", l.ReviewArgs, l.ReviewArgsCitation)
		collectGrant(t, owned, agent.Name, "ReviewOwnedFlags", l.ReviewOwnedFlags, l.ReviewArgsCitation)
	}
	wantArgs := map[string][]string{
		"claude": {"--setting-sources=user", "--strict-mcp-config", "--permission-mode", "default"},
		"codex":  {"--ephemeral"},
		"pi":     {"--no-approve", "--no-session"},
	}
	wantOwned := map[string][]string{
		"claude": {"--settings", "--setting-sources", "--plugin-dir", "--mcp-config", "--strict-mcp-config"},
		"codex": {
			"-C", "--cd", "--worktree", "--approve-for-me", "--dangerously-bypass-hook-trust", "--ephemeral",
			"--ignore-user-config",
		},
		"pi": {
			"--approve", "-a", "--no-approve", "-na", "--mcp-project-servers", "--no-session", "--session-dir",
		},
	}
	if !maps.EqualFunc(args, wantArgs, slices.Equal) {
		t.Errorf("ReviewArgs rows = %v, want %v", args, wantArgs)
	}
	if !maps.EqualFunc(owned, wantOwned, slices.Equal) {
		t.Errorf("ReviewOwnedFlags rows = %v, want %v", owned, wantOwned)
	}
}

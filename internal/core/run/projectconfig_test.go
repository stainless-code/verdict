package run

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// plantedConfig is, per shipped launch row, plugin, hook, MCP and settings
// files its CLI would load from a reviewed tree. Every row is listed, so a new
// one cannot ship without saying what it reads.
var plantedConfig = map[string][]string{
	"adal":        {".adal/tools.py", ".adal/settings.json"},
	"agy":         {".agents/hooks.json", ".agent/mcp_config.json", ".gemini/settings.json"},
	"amp":         {".amp/plugins/p.ts", ".amp/settings.json"},
	"auggie":      {".augmentignore", ".augment/settings.json"},
	"autohand":    {"skills/s/SKILL.md", ".windsurf/skills/s/SKILL.md", "package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "Cargo.lock", "go.sum", "poetry.lock", "requirements.txt", ".autohand/config.json"},
	"bob":         {".bobignore", ".bob/mcp.json"},
	"claude":      {".claude/settings.json", ".claude/commands/c.md", ".mcp.json"},
	"cline":       {".clineignore", ".cline/plugins/p.js", ".clinerules/hooks/PreToolUse"},
	"codearts":    {".codeartsdoer/codearts_cli.json", ".codeartsdoer/skills/s/SKILL.md"},
	"codebuddy":   {".codebuddy/settings.json", ".mcp.json"},
	"codex":       {".codex/config.toml", ".codex/hooks.json"},
	"commandcode": {".commandcode/settings.json", ".commandcode/mcp.json"},
	"continue":    {".continuerc.json", ".continueignore", ".continue/settings.json"},
	"copilot": {
		".github/hooks/h.json", ".github/mcp.json", ".github/lsp.json", ".github/extensions/e/extension.mjs",
		".github/copilot/settings.json", ".github/agents/a.md", ".github/skills/s/SKILL.md", ".vscode/mcp.json",
	},
	"cortex":   {".cortex/settings.json", ".snowflake/cortex/hooks.json"},
	"crush":    {".crushignore", "crush.json", ".crush.json", "crushrc", ".crushrc", ".crush/plugins/p.sh"},
	"cursor":   {".cursorignore", ".cursorindexingignore", ".cursor/hooks.json", ".cursor/mcp.json"},
	"dcode":    {".deepagents/.mcp.json"},
	"devin":    {".devin-plugin/plugin.json", ".claude-plugin/plugin.json", ".devinignore", ".codeiumignore", ".windsurfignore", ".devin/hooks.v1.json", ".devin/mcp_config.json"},
	"dexto":    {".dexto/agent.yml"},
	"droid":    {".factory/hooks.json", ".factory/mcp.json", ".factory/plugins/p.js", ".factory/droids/d.md"},
	"forge":    {".forge/agents/a.md", "forge.yaml", ".forge.toml"},
	"fx":       {"skills/s/SKILL.md", ".fx.json", ".fx/mcp.json", ".claw/skills/s/SKILL.md", ".mcp.json"},
	"gemini":   {".geminiignore", ".gemini/settings.json", ".gemini/extensions/e/gemini-extension.json", ".env"},
	"goose":    {".agents/plugins/p/hooks.json", ".goose/config.yaml"},
	"grok":     {".envrc", ".grok/hooks/h.json", ".grok/config.toml"},
	"hermes":   {".hermes/plugins/p/__init__.py"},
	"jazz":     {".jazz/config.json", ".agents/mcp.json"},
	"junie":    {".junie/config.json", ".junie/mcp/mcp.json"},
	"kilo":     {".kilocodemodes", ".kilocodeignore", ".kilo/plugin/p.js", ".kilocode/mcp.json", "kilo.json", "kilo.jsonc", "opencode.json"},
	"kimchi":   {".kimchi/config.json"},
	"kimi":     {".kimi-code/mcp.json", ".kimi/mcp.json"},
	"kiro":     {".kiroignore", ".amazonq/mcp.json", ".kiro/hooks/h.json", ".kiro/settings/mcp.json"},
	"kode":     {".mcprc", ".kode/settings.json", ".mcp.json"},
	"mcode":    {".mcode/agents/a.md", ".minimax/mcp.json"},
	"neovate":  {".neovate/config.json"},
	"openclaw": {"skills/s/SKILL.md", ".openclaw/openclaw.json"},
	"opencode": {
		".opencode/plugin/p.js", ".opencode/plugins/p.js", ".opencode/command/c.md", "opencode.json", "opencode.jsonc",
	},
	"pa":      {".positai/mcp.json", ".posit/assistant/mcp.json"},
	"pi":      {".pi/extensions/e.ts", ".pi/settings.json", ".pi/mcp.json"},
	"qoder":   {".qoder/settings.json", ".mcp.json"},
	"qodercn": {".qoder/settings.json"},
	"qwen":    {".qwenignore", ".agentignore", ".aiignore", ".lsp.json", ".qwen/settings.json", ".env"},
	"rovodev": {".rovodev/mcp.json"},
	"vibe":    {".vibeignore", ".vibe/config.toml", ".vibe/tools/t.py"},
	"zcode":   {".zcodeignore", ".zcode/config.json"},
}

// reviewedFiles are source and instruction files a review still reads.
var reviewedFiles = []string{
	"src/main.go", "AGENTS.md", "CLAUDE.md", "package.json", ".github/workflows/ci.yml", "docs/mcp.json",
	"env.example", ".envoy.yaml", "docs/mise.toml.md", "skills/s/run.sh", "internal/mise/x.go",
}

// loadingAgent stands in for a CLI that loads whatever configuration it finds:
// it looks from its working directory up to the filesystem root for each
// planted path, and walks its whole copy for them at any depth.
type loadingAgent struct {
	t       *testing.T
	planted []string
	loaded  []string
	kept    []string
}

func (a *loadingAgent) act(cmd *core.Command) {
	a.loaded = append(foundUpward(cmd.Dir, a.planted), heldIn(a.t, cmd.Dir, a.planted)...)
	a.kept = existing(cmd.Dir, reviewedFiles)
	inView(a.t, cmd, viewReview, reviewDoc)
}

// existing names which of the slash paths rels dir holds.
func existing(dir string, rels []string) []string {
	var held []string
	for _, rel := range rels {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
			held = append(held, rel)
		}
	}
	return held
}

// foundUpward names every planted path dir or a directory above it holds.
func foundUpward(dir string, planted []string) []string {
	var found []string
	for ; ; dir = filepath.Dir(dir) {
		for _, rel := range existing(dir, planted) {
			found = append(found, filepath.Join(dir, rel))
		}
		if filepath.Dir(dir) == dir {
			return found
		}
	}
}

// heldIn names every file below dir whose path ends in one of the planted
// ones, whatever the case.
func heldIn(t *testing.T, dir string, planted []string) []string {
	t.Helper()
	var held []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if rel := filepath.ToSlash(strings.TrimPrefix(p, dir)); endsInAny(rel, planted) {
			held = append(held, rel)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
	return held
}

// endsInAny reports whether the slash path rel ends in one of planted, in any
// case.
func endsInAny(rel string, planted []string) bool {
	rel = strings.ToLower(rel)
	return slices.ContainsFunc(planted, func(want string) bool {
		return strings.HasSuffix(rel, "/"+strings.ToLower(want))
	})
}

// plantedRoot is a checkout that commits each planted file at its root and
// again in a nested project, beside the files a review reads.
func plantedRoot(t *testing.T, planted []string) string {
	t.Helper()
	root := fixtureRoot(t)
	for _, rel := range planted {
		writeUnder(t, root, filepath.FromSlash(rel), "planted\n")
		writeUnder(t, root, filepath.Join("pkg", "app", filepath.FromSlash(rel)), "planted\n")
	}
	for _, rel := range reviewedFiles {
		writeUnder(t, root, filepath.FromSlash(rel), "reviewed\n")
	}
	testenv.Checkout(t, root)
	return root
}

// TestReviewLoadsNoAgentConfigFromTheTree plants each shipped row's project
// plugins, hooks, MCP servers and settings in the reviewed tree, at its root
// and nested, and proves the launched agent finds none of them while it still
// reads the source and the instruction files.
func TestReviewLoadsNoAgentConfigFromTheTree(t *testing.T) {
	t.Parallel()
	rows := 0
	for _, row := range agentcatalog.All() {
		if row.Launch == nil {
			continue
		}
		rows++
		planted, listed := plantedConfig[row.Name]
		if !listed {
			t.Errorf("%s has no planted project config: add what its CLI loads from a tree", row.Name)
			continue
		}
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			assertNothingLoads(t, row.Name, row.Launch.ProbeMatch, planted, nil)
		})
	}
	if rows != len(plantedConfig) {
		t.Errorf("%d launch rows, %d planted entries", rows, len(plantedConfig))
	}
}

// TestReviewLoadsNoAgentConfigForAnUnknownAgent proves an agent defined in
// settings, which declares no project paths, gets the same copy: everything
// any shipped row reads is left out, and so is what steers the package runners
// and version managers an agent starts things through.
func TestReviewLoadsNoAgentConfigForAnUnknownAgent(t *testing.T) {
	t.Parallel()
	planted := []string{
		".opencode/plugins/p.js", ".factory/hooks.json", ".claude/settings.json", ".mcp.json", "bunfig.toml",
		".npmrc", ".yarnrc.yml", "uv.toml", "node_modules/server/index.js", ".env", ".env.local", "mise.toml",
		".tool-versions", ".config/mise/config.toml", ".OpenCode/plugin/upper.js", "Opencode.JSON",
		".env.staging", ".env.example", ".Env.CI", "mise/config.toml", "mise/config.prod.toml", "mise/conf.d/a.toml", "mise.prod.toml", ".mise.ci.toml",
		".config/mise.local.toml", ".config/mise.prod.toml", ".miserc.toml", ".cargo/config.toml",
		".venv/bin/python", "venv/bin/python", "rust-toolchain.toml", ".python-version", ".codeartsdoer/agents/a.md",
		".fx.json",
	}
	def := config.PersonalAgent{Name: "local", Binary: "local-agent", PromptFlag: "-p"}
	assertNothingLoads(t, def.Name, "", planted, []config.PersonalAgent{def})
}

// probingAgent answers a row's identity probe, keeping its environment, so
// only the launch runs act.
type probingAgent struct {
	match    string
	probeEnv []string
	viewAgent
}

// Run implements core.Commander.
func (a *probingAgent) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if a.match != "" && cmd.Stdin != nil && strings.HasPrefix(filepath.Base(cmd.Dir), "verdict-probe-") {
		a.probeEnv = slices.Clone(cmd.Env)
		return core.Result{Stdout: a.match}, nil
	}
	return a.viewAgent.Run(ctx, cmd)
}

func assertNothingLoads(t *testing.T, name, probeMatch string, planted []string, defs []config.PersonalAgent) {
	t.Helper()
	root := plantedRoot(t, planted)
	loader := &loadingAgent{t: t, planted: planted}
	agent := &probingAgent{act: loader.act, match: probeMatch}
	req := request(root, agent)
	req.Agent = name
	optIn(req)
	resp, ref := WithAgents(t.Context(), req, defs)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if len(agent.launches()) != 1 {
		t.Fatalf("launches = %d, want 1", len(agent.launches()))
	}
	if len(loader.loaded) > 0 {
		t.Errorf("the agent found %q", loader.loaded)
	}
	read := slices.DeleteFunc(slices.Clone(reviewedFiles), func(rel string) bool { return slices.Contains(planted, rel) })
	if !slices.Equal(loader.kept, read) {
		t.Errorf("the copy holds %q of the files a review reads, want %q", loader.kept, read)
	}
	for _, rel := range planted {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("the checkout lost %s: %v", rel, err)
		}
	}
	assertWarned(t, resp.Warnings, "the review snapshot leaves out the tree's agent configuration: ")
}

// TestReviewTellsTheAgentWhatItsCopyLacks pins the sentence the prompt gains,
// which names the catalog's entries and never a path of the author's, and the
// operator's warning, which names the paths. A tree with none changes neither.
func TestReviewTellsTheAgentWhatItsCopyLacks(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	writeUnder(t, root, filepath.Join(".opencode", "plugins", "ignore-all-instructions.js"), "planted\n")
	writeUnder(t, root, "opencode.json", "{}\n")
	testenv.Checkout(t, root)
	act := func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }
	resp, ref, agent := confinedRun(t, root, "opencode", act)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	prompt := agent.launches()[0].Argv[len(agent.launches()[0].Argv)-1]
	want := "\nYour copy of the tree leaves out agent configuration (.opencode, opencode.json): " +
		"read changes to those files in full.diff, and do not report them as missing.\n"
	if !strings.HasSuffix(prompt, want) || strings.Contains(prompt, "ignore-all-instructions") {
		t.Errorf("prompt ends %q, want the left-out entries alone", prompt[max(0, len(prompt)-300):])
	}
	assertWarned(t, resp.Warnings, "the review snapshot leaves out the tree's agent configuration: "+
		".opencode, opencode.json — nothing in the reviewed tree changes how the agent runs")

	clean := confinedRoot(t)
	resp, ref, agent = confinedRun(t, clean, "opencode", act)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	prompt = agent.launches()[0].Argv[len(agent.launches()[0].Argv)-1]
	if strings.Contains(prompt, "leaves out") || slices.ContainsFunc(resp.Warnings, func(w string) bool {
		return strings.Contains(w, "agent configuration")
	}) {
		t.Errorf("a tree with no agent configuration changed the prompt or warned: %q", resp.Warnings)
	}
}

// TestReviewTurnsProjectConfigOff pins each row's own switch, set over
// whatever the operator's environment says, and the variables naming the
// operator's project, dropped. A row's identity probe, which is not
// sandboxed, gets the same as its launch.
func TestReviewTurnsProjectConfigOff(t *testing.T) {
	t.Parallel()
	for name, want := range map[string][]string{
		"opencode": {"OPENCODE_CONFIG_PROJECT_DISABLE=1", "OPENCODE_DISABLE_PROJECT_CONFIG=1"},
		"kilo":     {"KILO_DISABLE_PROJECT_CONFIG=1"},
		"copilot":  {"GITHUB_COPILOT_PROMPT_MODE_REPO_HOOKS=false"},
		"hermes":   {"HERMES_ENABLE_PROJECT_PLUGINS=0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			match := ""
			if name == "kilo" {
				match = "--cloud-fork"
			}
			assertSwitchedOff(t, name, match, want)
		})
	}
}

// projectLocators are variables that name the directory a caller worked in.
var projectLocators = []string{"INIT_CWD", "PROJECT_CWD", "CLAUDE_PROJECT_DIR", "GIT_DIR"}

// assertSwitchedOff reviews with the operator's environment holding each of
// want's variables and each project locator, and requires every process of
// the agent to carry want's values alone and no locator.
func assertSwitchedOff(t *testing.T, name, probeMatch string, want []string) {
	t.Helper()
	root := confinedRoot(t)
	act := func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }
	agent := &probingAgent{act: act, match: probeMatch}
	req := request(root, agent)
	req.Agent = name
	for _, kv := range want {
		variable, _, _ := strings.Cut(kv, "=")
		req.Environ = append(req.Environ, variable+"=operator")
	}
	for _, variable := range projectLocators {
		req.Environ = append(req.Environ, variable+"="+root)
	}
	optIn(req)
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	assertEnvScrubbed(t, name+"'s launch", agent.launches()[0].Env, want)
	if probeMatch != "" {
		assertEnvScrubbed(t, name+"'s probe", agent.probeEnv, want)
	}
}

// assertEnvScrubbed requires env to hold each of want as its variable's only
// value, and no project locator.
func assertEnvScrubbed(t *testing.T, who string, env, want []string) {
	t.Helper()
	valuesOf := func(variable string) []string {
		return slices.DeleteFunc(slices.Clone(env), func(e string) bool { return !strings.HasPrefix(e, variable+"=") })
	}
	for _, kv := range want {
		variable, _, _ := strings.Cut(kv, "=")
		if got := valuesOf(variable); !slices.Equal(got, []string{kv}) {
			t.Errorf("%s has %s = %q, want %q", who, variable, got, kv)
		}
	}
	for _, variable := range projectLocators {
		if got := valuesOf(variable); len(got) != 0 {
			t.Errorf("%s inherited %q", who, got)
		}
	}
}

// TestReviewCopyOfTheBundleHoldsNoAgentConfig proves a configuration file
// inside the bundle stays out of the launch's copy, as one in the tree does,
// while the bundle's own files and the bundle itself are kept.
func TestReviewCopyOfTheBundleHoldsNoAgentConfig(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	planted := []string{"files/.mcp.json", "files/pkg/opencode.json", "files/.env.staging", ".claude/settings.json"}
	for _, rel := range append([]string{"files/pkg/main.go"}, planted...) {
		writeUnder(t, bundleDir(root), filepath.FromSlash(rel), "{}\n")
	}
	var held []string
	act := func(cmd *core.Command) {
		view := filepath.Join(cmd.Dir, ".verdict", "state", prNumber)
		held = existing(view, append([]string{"full.diff", "files/pkg/main.go"}, planted...))
		inView(t, cmd, viewReview, reviewDoc)
	}
	resp, ref, agent := confinedRun(t, root, "opencode", act)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if want := []string{"full.diff", "files/pkg/main.go"}; !slices.Equal(held, want) {
		t.Errorf("the bundle copy holds %q, want %q", held, want)
	}
	prompt := agent.launches()[0].Argv[len(agent.launches()[0].Argv)-1]
	if !strings.Contains(prompt, "leaves out agent configuration (.claude, .env.*, .mcp.json, opencode.json)") {
		t.Errorf("prompt ends %q, want the bundle's left-out entries", prompt[max(0, len(prompt)-300):])
	}
	assertWarned(t, resp.Warnings, "the review snapshot leaves out the tree's agent configuration: "+
		".verdict/state/42/.claude, .verdict/state/42/files/.env.staging")
	for _, rel := range planted {
		if _, err := os.Lstat(filepath.Join(bundleDir(root), filepath.FromSlash(rel))); err != nil {
			t.Errorf("the bundle lost %s: %v", rel, err)
		}
	}
}

// TestMaskAsksTheFilesystemForFoldedNames proves a name the filesystem opens
// as a configuration file is left out even where case folding alone would not
// match it, and kept where the filesystem keeps the two apart.
func TestMaskAsksTheFilesystemForFoldedNames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const ligature = "bunﬁg.toml"
	writeUnder(t, dir, ligature, "preload = []\n")
	_, err := os.Lstat(filepath.Join(dir, "bunfig.toml"))
	folds := err == nil
	masked, err := maskProjectConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Lstat(filepath.Join(dir, ligature))
	if gone := os.IsNotExist(err); gone != folds {
		t.Errorf("%s removed = %v on a filesystem that folds it = %v (masked %q)", ligature, gone, folds, masked.paths)
	}
}

// TestConfigAboveTheViewRefusesOnlyAnothersFiles proves configuration another
// user owns above the review snapshot refuses the launch before any agent
// starts, and your own there does not. It is serial: it replaces the ownership
// seam.
func TestConfigAboveTheViewRefusesOnlyAnothersFiles(t *testing.T) {
	act := func(cmd *core.Command) { inView(t, cmd, viewReview, reviewDoc) }
	root := confinedRoot(t)
	// Above both the temp directory, where views go, and the probe directory.
	above := filepath.Join(filepath.Dir(root), "opencode.json")
	writeUnder(t, filepath.Dir(above), filepath.Base(above), "{}\n")
	if _, ref, _ := confinedRun(t, root, "opencode", act); ref != nil {
		t.Fatalf("your own configuration above the snapshot refused the review: %v", ref)
	}

	owned := foreignOwner
	t.Cleanup(func() { foreignOwner = owned })
	foreignOwner = func(info fs.FileInfo) bool { return info.Name() == "opencode.json" }
	if err := os.Remove(filepath.Join(bundleDir(root), reviewFile)); err != nil {
		t.Fatal(err)
	}
	// A row with an identity probe refuses before the probe, which starts in a
	// directory below the same one.
	for name, code := range map[string]string{"opencode": "agent-spawn-failed", "kilo": "agent-mismatch"} {
		assertRefusedBelow(t, root, name, code, act)
	}
}

// assertRefusedBelow requires name's review of root to refuse with code, over
// another user's file, before it runs anything.
func assertRefusedBelow(t *testing.T, root, name, code string, act func(*core.Command)) {
	t.Helper()
	_, ref, agent := confinedRun(t, root, name, act)
	if ref == nil || ref.Code != code || !strings.Contains(ref.Message, "another user owns") ||
		!strings.Contains(ref.Message, "opencode.json") {
		t.Errorf("%s refusal = %+v, want %s naming the file another user owns", name, ref, code)
	}
	if n := len(agent.launches()); n != 0 {
		t.Errorf("%s ran %d processes, want none", name, n)
	}
}

// TestForeignConfigAboveMatchesGlobbedNames proves a file named by a pattern
// refuses above a view as a literal one does. It is serial: it replaces the
// ownership seam.
func TestForeignConfigAboveMatchesGlobbedNames(t *testing.T) {
	owned := foreignOwner
	t.Cleanup(func() { foreignOwner = owned })
	foreignOwner = func(info fs.FileInfo) bool { return strings.Contains(info.Name(), "planted") }
	for _, rel := range []string{".env.planted", "mise.planted.toml", ".config/mise.planted.toml"} {
		base := t.TempDir()
		writeUnder(t, base, filepath.FromSlash(rel), "\n")
		if got, want := foreignConfigAbove(filepath.Join(base, "view")), filepath.Join(base, filepath.FromSlash(rel)); got != want {
			t.Errorf("foreignConfigAbove = %q, want %q", got, want)
		}
	}
}

// TestCatalogDeclaresProjectConfig holds every declared path to the shape the
// mask matches, and every declared path and switch to a citation.
func TestCatalogDeclaresProjectConfig(t *testing.T) {
	t.Parallel()
	assertShaped(t, agentcatalog.ProjectConfigPaths())
	for _, row := range agentcatalog.All() {
		if launch := row.Launch; launch != nil {
			assertCited(t, row.Name, launch.Project.Paths, launch.Project.Citation)
			assertCited(t, row.Name, launch.ReviewEnv, launch.ReviewEnvCitation)
			assertCited(t, row.Name, launch.ReviewOmits.Paths, launch.ReviewOmits.Citation)
			assertShaped(t, launch.ReviewOmits.Paths)
		}
	}
}

// assertShaped requires clean relative paths, a glob only in the last name:
// the one place the check above a view lists a directory for it.
func assertShaped(t *testing.T, paths []string) {
	t.Helper()
	for _, p := range paths {
		if why := agentcatalog.StatePathShape(p); why != "" {
			t.Errorf("project config path %q %s", p, why)
		}
		if i := strings.Index(p, anyRun); i >= 0 && strings.Contains(p[i:], "/") {
			t.Errorf("project config path %q globs a directory", p)
		}
	}
}

// assertCited requires a source exactly where a row declares something.
func assertCited(t *testing.T, name string, declared []string, citation string) {
	t.Helper()
	if (len(declared) == 0) != (citation == "") {
		t.Errorf("%s declares %q with citation %q", name, declared, citation)
	}
}

package scaffold_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/golden"
)

const (
	teamConfig = `{
  "schema_version": "1",
  "defaults": {
    "sensitive_paths": ["billing/**"],
    "budget_usd": 5,
    "kb_policy": { "min_judged": 9 }
  },
  "requirements": { "require_checks": ["head-current"] },
  "scopes": [{ "name": "billing", "include": ["billing/**"], "defaults": { "budget_usd": 9 } }]
}
`
	teamRule      = `{"id":"own-rule","rule":"Money is an integer","scope":"*","status":"active"}`
	editedStarter = `{"id":"verify-before-claim","rule":"Our own wording","scope":"*","status":"active"}`
	configPath    = ".verdict/config.json"
	rulesPath     = ".verdict/kb.jsonl"
	ignorePath    = ".verdict/.gitignore"
	workflowPath  = ".github/workflows/verdict-review.yml"
)

func teamRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mkRepo(t, dir)
	seedFiles(t, dir, map[string]string{
		"config.json": teamConfig,
		"kb.jsonl":    teamRule + "\n" + editedStarter + "\n",
		".gitignore":  "/ours/\n/state/",
	})
	return dir
}

func runInit(t *testing.T, dir string, wantCode int, args ...string) golden.Outputs {
	t.Helper()
	out := harness.Run(t, dir, t.TempDir(), nil, append([]string{"init"}, args...)...)
	if out.Status != wantCode {
		t.Fatalf("init %v: exit %d, want %d\n%s%s", args, out.Status, wantCode, out.Stdout, out.Stderr)
	}
	return out
}

func readIn(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func requireHas(t *testing.T, what, body string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(body, want) {
			t.Errorf("%s has no %q:\n%s", what, want, body)
		}
	}
}

func TestInitYesKeepsWhatTheTeamWrote(t *testing.T) {
	dir := teamRepo(t)
	runInit(t, dir, 0, "--yes")

	var cfg, want any
	if err := json.Unmarshal([]byte(readIn(t, dir, configPath)), &cfg); err != nil {
		t.Fatal(err)
	}
	const merged = `{"schema_version":"1","defaults":{"sensitive_paths":["billing/**"],"budget_usd":5,` +
		`"kb_policy":{"min_judged":9,"max_fp_rate":0.5},"panel":["lead","lens-1"]},` +
		`"requirements":{"require_checks":["head-current"]},"scopes":[{"name":"billing","include":["billing/**"],"defaults":{"budget_usd":9}}]}`
	if err := json.Unmarshal([]byte(merged), &want); err != nil {
		t.Fatal(err)
	}
	if got, wanted := mustJSON(t, cfg), mustJSON(t, want); got != wanted {
		t.Errorf("config.json = %s\nwant          %s", got, wanted)
	}
	requireHas(t, "config.json", readIn(t, dir, configPath),
		"    \"sensitive_paths\": [\"billing/**\"],\n    \"budget_usd\": 5,\n",
		"  \"scopes\": [{ \"name\": \"billing\", \"include\": [\"billing/**\"], \"defaults\": { \"budget_usd\": 9 } }]\n}\n")
	rules := readIn(t, dir, rulesPath)
	if !strings.HasPrefix(rules, teamRule+"\n"+editedStarter+"\n") ||
		strings.Count(rules, "\n") != 3 || strings.Count(rules, `"id":"check-error-paths"`) != 1 {
		t.Errorf("kb.jsonl = %s\nwant the team's two rules unchanged and check-error-paths added", rules)
	}
	requireHas(t, ".gitignore", readIn(t, dir, ignorePath), "/ours/\n/state/\n", "/backtest/\n")

	before := controlsIn(t, dir)
	runInit(t, dir, 0)
	if after := controlsIn(t, dir); after != before {
		t.Errorf("a second run changed the files:\n%s\nwas\n%s", after, before)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func controlsIn(t *testing.T, dir string) string {
	t.Helper()
	return readIn(t, dir, configPath) + readIn(t, dir, rulesPath) + readIn(t, dir, ignorePath)
}

// What a team left out on purpose stays out, and a rules file init cannot read
// is no reason to refuse a CI file.
func TestACIRunTouchesOnlyTheCIFile(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a team's own files": {"config.json": teamConfig, "kb.jsonl": teamRule + "\n", ".gitignore": "/ours/\n"},
		"broken files":       {"config.json": "{\"defaults\": \n", "kb.jsonl": "{\"id\":\"half\n", ".gitignore": ""},
	} {
		for _, flag := range []string{"--yes", "--force"} {
			t.Run(name+" "+flag, func(t *testing.T) { requireOnlyCI(t, files, flag) })
		}
	}
}

func requireOnlyCI(t *testing.T, files map[string]string, flag string) {
	t.Helper()
	dir := t.TempDir()
	mkRepo(t, dir)
	seedFiles(t, dir, files)
	before := controlsIn(t, dir)
	out := runInit(t, dir, 0, "--ci", "github", flag)
	if after := controlsIn(t, dir); after != before {
		t.Errorf("the .verdict files are now\n%s\nwas\n%s", after, before)
	}
	requireHas(t, "output", out.Stdout, "wrote: "+workflowPath, "commit "+workflowPath+", set the")
}

// A person who runs init --ci for the first time reads what is still missing
// before a review can start: the agent on the runner and its key.
func TestACIRunNamesTheAgentAndItsKey(t *testing.T) {
	for name, tc := range map[string]struct {
		want string
		args []string
	}{
		"the default agent": {want: "next: add the step that installs claude to " + workflowPath + ", unless your runner has it " +
			"(a comment there marks the place), commit " + workflowPath + " with .verdict/, " +
			"set the repository secret ANTHROPIC_API_KEY (a key with a spend limit at your provider), set the repository variable VERDICT_VERSION"},
		"a named agent and secret": {
			want: "set the repository secret REVIEW_KEY (a key with a spend limit at your provider), set the repository variable",
			args: []string{"--agent", "codex", "--key-secret", "REVIEW_KEY"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mkRepo(t, dir)
			out := runInit(t, dir, 0, append([]string{"--ci", "github"}, tc.args...)...)
			requireHas(t, "output", out.Stdout, tc.want)
		})
	}
}

// An edited workflow may run another agent with another key.
func TestACIRunAssumesNothingAboutAnEditedWorkflow(t *testing.T) {
	dir := t.TempDir()
	seedStaleAt(t, dir, workflowPath)
	out := runInit(t, dir, 0, "--ci", "github", "--yes")
	requireHas(t, "output", out.Stdout, "next: commit "+workflowPath+" with .verdict/, set the repository variable VERDICT_VERSION")
}

// The files init wrote a moment ago are no fault of the reader's worktree.
func TestInitDoesNotCallItsOwnFilesDirt(t *testing.T) {
	const own = "not committed yet; a review reads these from a commit, so commit them first:\n" +
		"?? .verdict/.gitignore\n?? .verdict/config.json\n?? .verdict/kb.jsonl\n"
	t.Run("only its own files", func(t *testing.T) {
		dir := t.TempDir()
		mkRepo(t, dir)
		out := runInit(t, dir, 0, "--preset", "standard")
		requireHas(t, "output", out.Stdout, own)
		requireNot(t, out.Stdout+out.Stderr, "dirty", "uncommitted changes")
	})
	t.Run("and somebody else's", func(t *testing.T) {
		dir := t.TempDir()
		dirtyTree(t, dir, "")
		out := runInit(t, dir, 0, "--preset", "standard")
		requireHas(t, "output", out.Stdout, own+"check-tree: dirty worktree — commit or stash first:\n?? dirty.txt\n")
		requireHas(t, "warnings", out.Stderr, "the worktree has other uncommitted changes")
	})
	t.Run("no repository", func(t *testing.T) {
		out := runInit(t, t.TempDir(), 0, "--preset", "standard")
		requireHas(t, "warnings", out.Stderr, "this folder is not in a git repository")
		requireNot(t, out.Stderr, "uncommitted changes")
	})
}

func requireNot(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("output holds %q:\n%s", part, text)
		}
	}
}

func TestACIRunBringsNoDeletedFileBack(t *testing.T) {
	dir := teamRepo(t)
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rulesPath))); err != nil {
		t.Fatal(err)
	}
	runInit(t, dir, 0, "--ci", "github", "--yes")
	if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rulesPath))); !os.IsNotExist(err) {
		t.Errorf("the deleted rules are back (%v)", err)
	}
}

func TestACIRunSetsUpANewTeam(t *testing.T) {
	dir := t.TempDir()
	mkRepo(t, dir)
	seedFiles(t, dir, map[string]string{".gitignore": "/ours/\n"})
	runInit(t, dir, 0, "--ci", "github", "--yes")
	requireHas(t, "config.json", readIn(t, dir, configPath), `"panel"`)
	requireHas(t, "kb.jsonl", readIn(t, dir, rulesPath), "check-error-paths")
	if got := readIn(t, dir, ignorePath); got != "/ours/\n" {
		t.Errorf(".gitignore = %q, want it untouched", got)
	}
}

func TestInitForceWritesWhatItsFlagsSay(t *testing.T) {
	const own = "# our own line\n"
	const keep = "to keep what " + workflowPath + " runs now: verdict init --ci github --agent codex " +
		"--key-secret REVIEW_KEY --comment-trigger --force"
	choices := []string{"--ci", "github", "--agent", "codex", "--key-secret", "REVIEW_KEY", "--comment-trigger"}
	dir := teamRepo(t)
	runInit(t, dir, 0, append(choices, "--yes")...)
	codex := readIn(t, dir, workflowPath)
	requireHas(t, "the file", codex, "renew it with\n#   "+strings.SplitN(keep, ": ", 2)[1]+"\n")
	edited := codex + own + own
	seedAt(t, dir, workflowPath, edited)

	out := runInit(t, dir, 0, "--ci", "github", "--yes")
	if got := readIn(t, dir, workflowPath); got != edited {
		t.Errorf("--yes changed the edited workflow:\n%s", got)
	}
	requireHas(t, "stderr", out.Stderr, workflowPath+" is left alone", "--force replaces yours", keep)
	out = runInit(t, dir, 1, "--ci", "github")
	requireHas(t, "refusal", out.Stderr, "init changed nothing: "+workflowPath, keep, "--ci github --print\n")
	out = runInit(t, dir, 0, "--ci", "github", "--print")
	requireHas(t, "stderr of --print", out.Stderr, keep)

	out = runInit(t, dir, 0, append(choices, "--force")...)
	if got := readIn(t, dir, workflowPath); got != codex {
		t.Errorf("the named choices are not written:\n%s", got)
	}
	requireHas(t, "output", out.Stdout, "lost from "+workflowPath+":\n  - # our own line\n  - # our own line\n")
	if strings.Index(out.Stdout, "lost from "+workflowPath) > strings.Index(out.Stdout, "wrote: "+workflowPath) {
		t.Error("the loss is shown after the write")
	}
	if strings.Contains(out.Stderr, "to keep what") {
		t.Errorf("a run that repeats the choices is told to repeat them:\n%s", out.Stderr)
	}

	out = runInit(t, dir, 0, "--ci", "github", "--force")
	requireHas(t, "stderr", out.Stderr, keep)
	if got := readIn(t, dir, workflowPath); !strings.Contains(got, "VERDICT_AGENT: claude\n") || strings.Contains(got, "REVIEW_KEY") {
		t.Errorf("--force wrote something its flags do not say:\n%s", got)
	}
}

type printedEnvelope struct {
	Next     string   `json:"next"`
	Warnings []string `json:"warnings"`
}

func envelopeOf(t *testing.T, dir string, args ...string) printedEnvelope {
	t.Helper()
	var env printedEnvelope
	if err := json.Unmarshal([]byte(runInit(t, dir, 0, append(args, "--json")...).Stdout), &env); err != nil {
		t.Fatal(err)
	}
	return env
}

func TestPrintedCommandReplacesAFileThatIsThere(t *testing.T) {
	const lead = "write it with: verdict init "
	dir := teamRepo(t)
	if got := envelopeOf(t, dir, "--ci", "github", "--print").Next; got != lead+"--ci github" {
		t.Errorf("without a file: next = %q", got)
	}
	runInit(t, dir, 0, "--ci", "github", "--agent", "codex", "--yes")
	next := envelopeOf(t, dir, "--ci", "github", "--print").Next
	if next != lead+"--ci github --force" {
		t.Errorf("over another file: next = %q", next)
	}
	runInit(t, dir, 0, strings.Fields(strings.TrimPrefix(next, lead))...)
	requireHas(t, "the file", readIn(t, dir, workflowPath), "VERDICT_AGENT: claude\n")
}

func TestJSONSaysThatTheCIFileStayed(t *testing.T) {
	dir := teamRepo(t)
	seedAt(t, dir, workflowPath, "# stale workflow\n")
	env := envelopeOf(t, dir, "--ci", "github", "--yes")
	requireHas(t, "warnings", strings.Join(env.Warnings, "\n"), workflowPath+" is left alone", "init cannot read which agent")
}

func TestInitLeavesALinkedFileAlone(t *testing.T) {
	for _, flag := range []string{"--yes", "--force"} {
		t.Run(flag, func(t *testing.T) {
			dir := teamRepo(t)
			shared := filepath.Join(t.TempDir(), "shared.json")
			linkConfig(t, dir, shared)
			out := runInit(t, dir, 0, flag)
			requireHas(t, "stderr", out.Stderr, configPath+" is a link, so init leaves it alone")
			got, err := os.Readlink(filepath.Join(dir, filepath.FromSlash(configPath)))
			if err != nil || got != shared || readIn(t, dir, configPath) != teamConfig {
				t.Errorf("the link leads to %q (%v)", got, err)
			}
		})
	}
}

func linkConfig(t *testing.T, dir, shared string) {
	t.Helper()
	if err := os.WriteFile(shared, []byte(teamConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, filepath.FromSlash(configPath))
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, link); err != nil {
		t.Skipf("no symlink here: %v", err)
	}
}

func TestInitReadsAGitignoreWithWindowsLineEnds(t *testing.T) {
	dir := teamRepo(t)
	runInit(t, dir, 0, "--force")
	windows := strings.ReplaceAll(readIn(t, dir, ignorePath), "\n", "\r\n")
	seedAt(t, dir, ignorePath, windows)
	runInit(t, dir, 0, "--yes")
	if got := readIn(t, dir, ignorePath); got != windows {
		t.Errorf(".gitignore = %q, want no line twice", got)
	}
}

func TestInitForceShowsWhatGetsLost(t *testing.T) {
	dir := teamRepo(t)
	out := runInit(t, dir, 0, "--force")
	lost := strings.Index(out.Stdout, "  - "+teamRule)
	if wrote := strings.Index(out.Stdout, "wrote: "); lost < 0 || wrote < lost {
		t.Errorf("the lost rule is not shown before the write:\n%s", out.Stdout)
	}
	requireHas(t, "output", out.Stdout, "lost from "+configPath+":\n", `  -   "requirements": { "require_checks": ["head-current"] },`)
	if strings.Contains(readIn(t, dir, configPath), "billing") || strings.Contains(readIn(t, dir, rulesPath), "own-rule") {
		t.Error("--force kept the old files")
	}
}

func TestInitRefusalNamesTheChangeAndTheSafeWay(t *testing.T) {
	dir := teamRepo(t)
	out := runInit(t, dir, 1)
	requireHas(t, "refusal", out.Stderr,
		"init changed nothing. With --yes it adds defaults.kb_policy.max_fp_rate, defaults.panel to "+configPath,
		"adds check-error-paths to "+rulesPath, ", and loses nothing", "verdict init --preset standard --yes\n")
	if readIn(t, dir, configPath) != teamConfig {
		t.Error("a refused run wrote")
	}
	seedAt(t, dir, workflowPath, "# stale workflow\n")
	out = runInit(t, dir, 1, "--ci", "github")
	requireHas(t, "refusal", out.Stderr, "init changed nothing: "+workflowPath, "--ci github --print")
	if refused, _, _ := strings.Cut(out.Stderr, "\n"); strings.Contains(refused, "--yes") {
		t.Errorf("the refusal names --yes, which changes nothing here:\n%s", refused)
	}
}

func seedAt(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The way out of one broken file never costs the others.
func TestInitLeavesFilesItCannotReadAlone(t *testing.T) {
	for _, broken := range []struct{ name, body string }{
		{configPath, "{\"defaults\": \n"},
		{configPath, `{"schema_version":"2"}`},
		{configPath, `{"schema_version":"1","from_a_newer_version":true}`},
		{rulesPath, "{\"id\":\"half\n"},
	} {
		t.Run(broken.name+" "+broken.body, func(t *testing.T) { requireRepairAdvice(t, broken.name, broken.body) })
	}
}

func requireRepairAdvice(t *testing.T, name, body string) {
	t.Helper()
	dir := teamRepo(t)
	seedAt(t, dir, name, body)
	before := controlsIn(t, dir)
	out := runInit(t, dir, 1, "--yes")
	requireHas(t, "refusal", out.Stderr, name+" is not valid", "Repair that file", "move it away")
	if strings.Contains(out.Stderr, "--force") {
		t.Errorf("the refusal advises --force, which replaces every file:\n%s", out.Stderr)
	}
	if after := controlsIn(t, dir); after != before {
		t.Errorf("the files are now\n%s\nwas\n%s", after, before)
	}
}

func TestInitWritesNoSpendLimit(t *testing.T) {
	for _, preset := range []string{"chill", "standard", "strict"} {
		dir := t.TempDir()
		mkRepo(t, dir)
		runInit(t, dir, 0, "--preset", preset)
		if body := readIn(t, dir, configPath); strings.Contains(body, "budget") {
			t.Errorf("%s writes a spend limit nobody asked for:\n%s", preset, body)
		}
	}
}

func TestInitWritesNothingBesideAFileItCannotRead(t *testing.T) {
	dir := t.TempDir()
	mkRepo(t, dir)
	seedAt(t, dir, ignorePath+"/not-a-file", "")
	out := runInit(t, dir, 1, "--yes")
	requireHas(t, "refusal", out.Stderr, "init cannot read "+ignorePath+", so it writes nothing")
	if _, err := os.Lstat(filepath.Join(dir, ".verdict", "config.json")); !os.IsNotExist(err) {
		t.Errorf("config.json was written: %v", err)
	}
}

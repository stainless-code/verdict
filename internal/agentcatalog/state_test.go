package agentcatalog

import (
	"maps"
	"path"
	"slices"
	"strings"
	"testing"
)

func TestStatePathsAreCitedAndShaped(t *testing.T) {
	writable := map[string][]string{
		"claude": {
			".claude/debug", ".claude/.credentials.json*", "Library/Caches/claude-cli-nodejs", "Library/Keychains",
		},
	}
	readOnly := map[string][]string{
		"claude": {
			".claude.json", ".claude/settings.json", ".claude/settings.local.json", ".claude/plugins",
			".claude/skills", ".claude/agents", ".claude/commands", ".claude/hooks", ".claude/output-styles",
			".claude/CLAUDE.md", ".claude/shell-snapshots", ".claude/session-env", ".claude/sessions",
			".claude/todos", ".claude/file-history", ".claude/backups", ".claude/cache", ".claude/statsig",
		},
		"agy":      {".gemini"},
		"codex":    {".codex"},
		"opencode": {".config/opencode", ".cache/opencode", ".local/share/opencode", ".local/state/opencode"},
		"pi":       {".pi"},
	}
	gotW, gotR := collectState(t)
	if !maps.EqualFunc(gotW, writable, slices.Equal) || !maps.EqualFunc(gotR, readOnly, slices.Equal) {
		t.Errorf("writable = %q, read-only = %q; want %q and %q", gotW, gotR, writable, readOnly)
	}
}

func collectState(t *testing.T) (writable, readOnly map[string][]string) {
	t.Helper()
	writable, readOnly = map[string][]string{}, map[string][]string{}
	for _, agent := range All() {
		l := agent.Launch
		if l == nil || len(l.StateWritable) == 0 && len(l.StateReadOnly) == 0 {
			continue
		}
		if len(l.StateWritable) > 0 {
			writable[agent.Name] = l.StateWritable
		}
		readOnly[agent.Name] = l.StateReadOnly
		checkStatePaths(t, agent.Name, l)
	}
	return writable, readOnly
}

func checkStatePaths(t *testing.T, name string, l *Launch) {
	t.Helper()
	if l.StateCitation == "" {
		t.Errorf("%s declares state paths without a citation", name)
	}
	checkStateShapes(t, name, l)
	for _, w := range l.StateWritable {
		if r, ok := overlapping(w, l.StateReadOnly); ok {
			t.Errorf("%s writable %q reaches its read-only %q", name, w, r)
		}
	}
	checkStartupDirs(t, name, l)
}

func checkStartupDirs(t *testing.T, name string, l *Launch) {
	t.Helper()
	for _, d := range l.StateDirs {
		if !slices.ContainsFunc(l.StateReadOnly, func(r string) bool { return strings.HasPrefix(d, r+"/") }) {
			t.Errorf("%s startup directory %q sits in no read-only entry", name, d)
		}
	}
}

func checkStateShapes(t *testing.T, name string, l *Launch) {
	t.Helper()
	for _, rel := range slices.Concat(l.StateWritable, l.StateReadOnly, l.StateDirs) {
		if why := StatePathShape(strings.TrimSuffix(rel, "*")); why != "" {
			t.Errorf("%s state path %q: %s", name, rel, why)
		}
	}
	for _, rel := range slices.Concat(l.StateWritable, l.StateDirs) {
		if slices.Contains(strings.Split(rel, "/"), "*") {
			t.Errorf("%s writable or startup path %q has a * segment, which only a read-only entry may", name, rel)
		}
	}
}

func overlapping(w string, readOnly []string) (string, bool) {
	stem := strings.TrimSuffix(w, "*")
	for _, r := range readOnly {
		switch {
		case stem != w && strings.HasPrefix(r, stem):
			return r, true
		case r == stem, strings.HasPrefix(stem, r+"/"):
			return r, true
		case strings.HasPrefix(r, stem+"/") && strings.Contains(path.Base(r), "."):
			return r, true
		}
	}
	return "", false
}

func TestTrustedStateIsEphemeralOrScoped(t *testing.T) {
	want := map[string][]EphemeralVar{
		"opencode": {
			{
				Name: "XDG_DATA_HOME", Root: ".local/share", Seed: []string{"opencode/auth.json", "opencode/mcp-auth.json"},
				LoginDB: &LoginDB{Path: "opencode/opencode.db", Env: "OPENCODE_DB", Into: "opencode/auth.json"},
			},
			{Name: "XDG_STATE_HOME", Root: ".local/state"},
		},
		"codex": {{Name: "CODEX_HOME", Root: ".codex", Seed: []string{"auth.json", "config.toml"}}},
		"pi":    {{Name: "PI_CODING_AGENT_DIR", Root: ".pi/agent", Seed: []string{"auth.json", "models.json", "settings.json"}}},
	}
	for name, vars := range want {
		a, _ := Lookup(name)
		if got := a.Launch.StateEphemeral; !slices.EqualFunc(got, vars, sameEphemeral) {
			t.Errorf("%s ephemeral = %+v, want %+v", name, got, vars)
		}
	}
	checkPiSettingsKeys(t)
	claude, _ := Lookup("claude")
	if p := claude.Launch.ProjectState; p == nil || p.Root != ".claude/projects" || p.MaxSlug != 200 ||
		!slices.Equal(p.ReadOnly, []string{"memory"}) {
		t.Errorf("claude project state = %+v", p)
	}
}

func checkPiSettingsKeys(t *testing.T) {
	t.Helper()
	pi, _ := Lookup("pi")
	keys := pi.Launch.StateEphemeral[0].SeedKeys["settings.json"]
	banned := []string{
		"extensions", "packages", "skills", "prompts", "themes", "shellPath", "shellCommandPrefix", "npmCommand",
		"selfUpdateCommand", "externalEditor", "sessionDir",
	}
	if len(keys) == 0 || slices.ContainsFunc(keys, func(k string) bool { return slices.Contains(banned, k) }) {
		t.Errorf("pi's settings keep %q, want model and network keys alone", keys)
	}
}

func TestNoWritableRealHomeStateButClaudes(t *testing.T) {
	for _, agent := range All() {
		if l := agent.Launch; l != nil && agent.Name != "claude" && (len(l.StateWritable) > 0 || l.ProjectState != nil) {
			t.Errorf("%s writes real HOME state: %q (project %+v)", agent.Name, l.StateWritable, l.ProjectState)
		}
	}
}

func sameEphemeral(a, b EphemeralVar) bool {
	return a.Name == b.Name && a.Root == b.Root && slices.Equal(a.Seed, b.Seed) &&
		(a.LoginDB == nil) == (b.LoginDB == nil) && (a.LoginDB == nil || *a.LoginDB == *b.LoginDB)
}

func TestSourcedCodeIsNeverWritable(t *testing.T) {
	code := []string{
		"shell_snapshots", "shell-snapshots", "session-env", "shell", "bin", "node_modules", "plugins",
		"plugin", "extensions", "hooks", "skills", "agents", "commands", "rules", "prompts", "packages",
		"memory", "npm", "install",
	}
	namesCode := func(w string) bool {
		return slices.ContainsFunc(strings.Split(strings.TrimSuffix(w, "*"), "/"), func(seg string) bool {
			return slices.Contains(code, seg)
		})
	}
	for _, agent := range All() {
		if agent.Launch == nil {
			continue
		}
		if i := slices.IndexFunc(agent.Launch.StateWritable, namesCode); i >= 0 {
			t.Errorf("%s writable %q names a code directory", agent.Name, agent.Launch.StateWritable[i])
		}
	}
}

func TestConfinementIsCitedAndNarrow(t *testing.T) {
	got := map[string]string{}
	for _, agent := range All() {
		if l := agent.Launch; l != nil && l.Confinement != "" {
			got[agent.Name] = l.Confinement
			checkConfinementCited(t, agent.Name, l)
		}
	}
	want := map[string]string{"claude": "own-writes", "codex": "own-sandbox"}
	if !maps.Equal(got, want) {
		t.Errorf("confinement = %v, want %v", got, want)
	}
	if codex, _ := Lookup("codex"); len(codex.Launch.SnapshotWriteArgs) == 0 {
		t.Error("codex runs its own sandbox without the args that start it")
	}
}

func checkConfinementCited(t *testing.T, name string, l *Launch) {
	t.Helper()
	if l.ConfinementCitation == "" {
		t.Errorf("%s confines itself without a citation", name)
	}
}

func TestStatePathShape(t *testing.T) {
	for _, ok := range []string{".claude", ".local/share/opencode", "Library/Keychains", ".claude.json"} {
		if why := StatePathShape(ok); why != "" {
			t.Errorf("StatePathShape(%q) = %q, want none", ok, why)
		}
	}
	for _, bad := range []string{"", ".", "..", "../x", "a/../b", "a/", "./a", "/abs", `a\b`, "C:x", "a//b"} {
		if StatePathShape(bad) == "" {
			t.Errorf("StatePathShape(%q) passed, want a refusal", bad)
		}
	}
}

func TestSeedKeysAreCopiedPerLookup(t *testing.T) {
	codex, _ := Lookup("codex")
	keys := codex.Launch.StateEphemeral[0].SeedKeys[fileCodexConfig]
	want := keys[0]
	keys[0] = "mcp_servers"
	again, _ := Lookup("codex")
	if got := again.Launch.StateEphemeral[0].SeedKeys[fileCodexConfig][0]; got != want {
		t.Errorf("a later lookup's first codex seed key = %q, want %q", got, want)
	}
}

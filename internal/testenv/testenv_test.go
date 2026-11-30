package testenv_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/envsecret"
	"github.com/stainless-code/verdict/internal/testenv"
)

// secretNames are planted in the parent and must never reach a child.
var secretNames = []string{
	"GH_TOKEN",
	"GITHUB_TOKEN",
	"ANTHROPIC_API_KEY",
	"NPM_TOKEN",
	"AWS_SECRET_ACCESS_KEY",
	"AWS_REGION",
	"VERDICT_TOKEN",
	"SSH_AUTH_SOCK",
}

// TestBaseKeepsSecretsOutOfChildren proves the deny predicate end to end: the
// parent plants a fake GH_TOKEN (and friends), and a real child process
// reports which of them it can still read. None may survive.
func TestBaseKeepsSecretsOutOfChildren(t *testing.T) {
	for _, name := range secretNames {
		t.Setenv(name, "fake-credential-value")
	}
	report := filepath.Join(t.TempDir(), "child-env.txt")
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBaseChildProcess$")
	cmd.Env = append(testenv.Base(nil), "TESTENV_REPORT="+report)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("read child report: %v", err)
	}
	if leaked := strings.TrimSpace(string(raw)); leaked != "" {
		t.Fatalf("child inherited secret-shaped variables:\n%s", leaked)
	}
}

// TestBaseChildProcess is the child half of TestBaseKeepsSecretsOutOfChildren.
// It is inert in a normal suite run (no TESTENV_REPORT).
func TestBaseChildProcess(t *testing.T) {
	report := os.Getenv("TESTENV_REPORT")
	if report == "" {
		return
	}
	var leaked []string
	for _, name := range secretNames {
		if _, ok := os.LookupEnv(name); ok {
			leaked = append(leaked, name)
		}
	}
	if err := os.WriteFile(report, []byte(strings.Join(leaked, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
}

// agentNames are the variables a caller's agent setup exports; each one
// would change what a fake agent's launch does.
var agentNames = []string{
	"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR",
	"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
	"OPENCODE_DB", "ANTHROPIC_API_KEY", "GEMINI_API_KEY",
}

// TestClearAgentEnvUnsetsAndRestores proves each variable is absent, not
// merely empty, for the test that cleared it, and is the caller's again after.
func TestClearAgentEnvUnsetsAndRestores(t *testing.T) {
	for _, name := range agentNames {
		t.Setenv(name, "/caller/"+name)
	}
	t.Run("cleared", func(t *testing.T) {
		testenv.ClearAgentEnv(t)
		requireAgentNamesAbsent(t)
	})
	requireCallerValues(t)
}

// requireAgentNamesAbsent fails for each agent variable that is still set.
func requireAgentNamesAbsent(t *testing.T) {
	t.Helper()
	for _, name := range agentNames {
		if got, ok := os.LookupEnv(name); ok {
			t.Errorf("%s is still set to %q", name, got)
		}
	}
}

// requireCallerValues fails for each agent variable the test did not give back.
func requireCallerValues(t *testing.T) {
	t.Helper()
	for _, name := range agentNames {
		if got := os.Getenv(name); got != "/caller/"+name {
			t.Errorf("%s after the test = %q, want the caller's value", name, got)
		}
	}
}

// TestIsolateHomeMovesTheProcessHome proves the process home and every
// directory resolved through it move under one new empty directory, the agent
// variables go, and remove takes the directory with what was written there.
func TestIsolateHomeMovesTheProcessHome(t *testing.T) {
	for _, name := range append([]string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"}, agentNames...) {
		t.Setenv(name, "/caller/"+name)
	}
	remove, err := testenv.IsolateHome()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remove)
	requireAgentNamesAbsent(t)
	home := requireEmptyHome(t)
	requireProfileDirs(t, home)
	if err := os.WriteFile(filepath.Join(home, "written"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	remove()
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("stat %q after remove = %v, want not exist", home, err)
	}
}

// requireEmptyHome returns HOME, failing unless it names an empty directory.
func requireEmptyHome(t *testing.T) string {
	t.Helper()
	home := os.Getenv("HOME")
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("HOME %q holds %d entries (%v), want an empty directory", home, len(entries), err)
	}
	return home
}

// requireProfileDirs fails for each Windows profile variable that does not
// resolve under home.
func requireProfileDirs(t *testing.T, home string) {
	t.Helper()
	sep := string(os.PathSeparator)
	for name, want := range map[string]string{
		"USERPROFILE":  home,
		"APPDATA":      home + sep + "AppData" + sep + "Roaming",
		"LOCALAPPDATA": home + sep + "AppData" + sep + "Local",
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// TestAgentVariablesNeverReachAChild proves both environments a fixture can
// hand a launch drop the caller's agent variables and keep the rest.
func TestAgentVariablesNeverReachAChild(t *testing.T) {
	caller := []string{"PATH=/bin"}
	for _, name := range agentNames {
		t.Setenv(name, "/caller/"+name)
		caller = append(caller, name+"=/caller/"+name)
	}
	if got := testenv.WithoutAgentEnv(caller); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Errorf("WithoutAgentEnv = %q, want only PATH", got)
	}
	for _, kv := range testenv.Base(nil) {
		if name, _, _ := strings.Cut(kv, "="); slices.Contains(agentNames, name) {
			t.Errorf("Base kept %s", kv)
		}
	}
}

// TestGitConfigPinsRepositories proves the emitted GIT_CONFIG_* entries
// actually govern git, and that a hostile host global config is ignored.
func TestGitConfigPinsRepositories(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	hostile := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(hostile,
		[]byte("[commit]\n\tgpgsign = true\n[core]\n\tautocrlf = true\n[init]\n\tdefaultBranch = trunk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", hostile)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.autocrlf")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	want := map[string]string{
		"core.autocrlf":      "false",
		"commit.gpgsign":     "false",
		"tag.gpgsign":        "false",
		"init.defaultBranch": "main",
		"core.longpaths":     "true",
		"maintenance.auto":   "false",
		"gc.auto":            "0",
	}
	for key, value := range want {
		cmd := exec.CommandContext(t.Context(), "git", "config", "--get", key)
		cmd.Dir = t.TempDir()
		cmd.Env = testenv.Base(nil)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git config --get %s: %v", key, err)
		}
		if got := strings.TrimSpace(string(out)); got != value {
			t.Errorf("git config --get %s = %q, want %q", key, got, value)
		}
	}
}

// TestGitConfigPinsTheSystemScope proves the system scope names an empty file
// rather than the host's /etc/gitconfig: GIT_CONFIG_NOSYSTEM is one line a
// child can lose, and the pinned path still reads nothing.
func TestGitConfigPinsTheSystemScope(t *testing.T) {
	var system string
	for _, kv := range testenv.GitConfig() {
		if name, value, _ := strings.Cut(kv, "="); name == "GIT_CONFIG_SYSTEM" {
			system = value
		}
	}
	if system == "" {
		t.Fatal("GitConfig leaves GIT_CONFIG_SYSTEM unset; a child without GIT_CONFIG_NOSYSTEM reads the host's system config")
	}
	fi, err := os.Stat(system)
	if err != nil {
		t.Fatalf("GIT_CONFIG_SYSTEM = %q: %v", system, err)
	}
	if !fi.Mode().IsRegular() || fi.Size() != 0 {
		t.Errorf("GIT_CONFIG_SYSTEM = %q (mode %v, %d bytes); want an empty regular file",
			system, fi.Mode(), fi.Size())
	}
}

// TestEvalsHelperMatchesGo proves the shell twin (evals/lib/testenv.sh) drops
// the same names and exports the same git config as testenv.Base, so the Go
// harnesses and the evals cannot drift into two policies.
func TestEvalsHelperMatchesGo(t *testing.T) {
	got := evalsHelperEnv(t)
	checkEvalsDropped(t, got)
	for _, name := range agentNames {
		if value, ok := got[name]; ok {
			t.Errorf("evals helper kept %s=%s", name, value)
		}
	}
	checkEvalsGitConfig(t, got)
}

// checkEvalsDropped asserts the shell helper removed every planted name.
func checkEvalsDropped(t *testing.T, got map[string]string) {
	t.Helper()
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN", "NPM_TOKEN", "AWS_SECRET_ACCESS_KEY", "AWS_REGION", "SOME_KEY"} {
		if _, ok := got[name]; ok {
			t.Errorf("evals helper kept %s", name)
		}
	}
}

// checkEvalsGitConfig asserts the shell helper exported the same pinned keys
// and values as GitConfig.
func checkEvalsGitConfig(t *testing.T, got map[string]string) {
	t.Helper()
	for _, kv := range testenv.GitConfig() {
		name, value, _ := strings.Cut(kv, "=")
		if name == "GIT_CONFIG_GLOBAL" || name == "GIT_CONFIG_SYSTEM" {
			checkEmptyConfigPath(t, got, name)
			continue
		}
		checkEnvValue(t, got, name, value)
	}
}

// checkEmptyConfigPath accepts any path: both sides point at an empty file,
// but the eval harness owns its sandbox copy.
func checkEmptyConfigPath(t *testing.T, got map[string]string, name string) {
	t.Helper()
	if got[name] == "" {
		t.Errorf("evals helper left %s unset", name)
	}
}

// checkEnvValue asserts one exported value matches the Go helper's.
func checkEnvValue(t *testing.T, got map[string]string, name, value string) {
	t.Helper()
	if got[name] != value {
		t.Errorf("evals helper %s = %q, want %q", name, got[name], value)
	}
}

// evalsHelperEnv runs the shell twin with planted credentials and returns
// the environment it exports.
func evalsHelperEnv(t *testing.T) map[string]string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("evals helper is bash; the Windows lane runs Go tests only")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	helper, err := filepath.Abs(filepath.Join("..", "..", "evals", "lib", "testenv.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bash, "-c", `. "$1"; testenv_init "$2"; env`,
		"bash", helper, t.TempDir())
	cmd.Env = append(os.Environ(),
		"GH_TOKEN=fake", "GITHUB_TOKEN=fake", "NPM_TOKEN=fake",
		"AWS_SECRET_ACCESS_KEY=fake", "AWS_REGION=fake", "SOME_KEY=fake")
	for _, name := range agentNames {
		cmd.Env = append(cmd.Env, name+"=/caller/"+name)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("evals helper: %v\n%s", err, out)
	}
	return parseEnv(t, string(out))
}

// TestSecretPredicateMatchesShell pins the shared suffix rule on the shapes
// this predicate names, including rotation suffixes.
func TestSecretPredicateMatchesShell(t *testing.T) {
	names := []string{
		"GH_TOKEN", "GITHUB_TOKEN", "NPM_TOKEN", "NPM_TOKEN_2", "SOME_KEY",
		"ANTHROPIC_API_KEY", "AWS_SECRET_ACCESS_KEY", "SSH_AUTH_SOCK",
		"VERDICT_TOKEN_10", "PASSWORD", "PATH", "HOME", "PWD", "TOKENIZER",
	}
	for _, name := range names {
		want := envsecret.IsSecret(name)
		got := shellSaysSecret(t, name)
		if got != want {
			t.Errorf("%s: shell says secret=%v, Go says %v", name, got, want)
		}
	}
}

// shellSaysSecret runs testenv_is_secret from the shell helper for one name.
func shellSaysSecret(t *testing.T, name string) bool {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	helper, err := filepath.Abs(filepath.Join("..", "..", "evals", "lib", "testenv.sh"))
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(name)
	script := `. "$1"; if testenv_is_secret "$2"; then echo yes; else echo no; fi`
	out, err := exec.CommandContext(t.Context(), bash, "-c", script, "bash", helper, lower).Output()
	if err != nil {
		t.Fatalf("shell predicate: %v", err)
	}
	return strings.TrimSpace(string(out)) == "yes"
}

// parseEnv turns env(1) output into a map.
func parseEnv(t *testing.T, out string) map[string]string {
	t.Helper()
	env := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		name, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		env[name] = value
	}
	return env
}

// TestUntilWaitsForTheCondition proves Until polls instead of sampling once.
func TestUntilWaitsForTheCondition(t *testing.T) {
	t.Parallel()
	calls := 0
	testenv.Until(t, func() bool {
		calls++
		return calls >= 3
	})
	if calls < 3 {
		t.Errorf("Until sampled the condition %d times; want at least 3", calls)
	}
}

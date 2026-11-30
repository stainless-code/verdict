package testenv

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

// agentRelocation are the variables that move an agent's state, config,
// cache, or login database out of HOME. Inherited, they point a fake agent's
// launch at the caller's own directories: the result then depends on who ran
// the suite, and the review sandbox denies the writes a fixture expects below
// its HOME.
var agentRelocation = []string{
	"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR",
	"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
	"OPENCODE_DB",
}

// agentKeys are the API keys whose mere presence changes what a launch warns
// about. [Base] needs no entry for them: it drops every secret-shaped name.
var agentKeys = []string{"ANTHROPIC_API_KEY", "GEMINI_API_KEY"}

// ClearAgentEnv unsets the agent relocation variables and API keys until tb
// ends, for a test whose launch inherits the process environment. It sets
// them through tb.Setenv, so it panics in a parallel test; such a test
// passes [WithoutAgentEnv] on its request instead.
func ClearAgentEnv(tb testing.TB) {
	tb.Helper()
	for _, name := range slices.Concat(agentRelocation, agentKeys) {
		// Setenv is here to restore the caller's value; the variable must
		// then be absent, because empty and unset are different inputs.
		tb.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			tb.Fatal(err)
		}
	}
}

// homeVars are the variables a home and the state below it resolve through,
// each with its directory under an isolated home. All but HOME are Windows's.
var homeVars = [][2]string{
	{"HOME", "."},
	{"USERPROFILE", "."},
	{"APPDATA", "AppData/Roaming"},
	{"LOCALAPPDATA", "AppData/Local"},
}

// IsolateHome moves the calling process to a new empty home: it unsets the
// variables [ClearAgentEnv] unsets and points HOME and the Windows profile
// variables into that directory, so code a test runs in-process writes there
// instead of under the caller's home. It is for a TestMain, which has no
// [testing.TB]; call remove, never nil, after m.Run. A child the suite
// re-executes keeps the environment its parent built, so its TestMain must
// not call this.
func IsolateHome() (remove func(), err error) {
	remove = func() {}
	for _, name := range slices.Concat(agentRelocation, agentKeys) {
		if err := os.Unsetenv(name); err != nil {
			return remove, jq.Sealed("unset "+name, err)
		}
	}
	home, err := os.MkdirTemp("", "verdict-testenv-home-")
	if err != nil {
		return remove, jq.Sealed("make the isolated home", err)
	}
	// A directory that will not go is the temp cleaner's: no test result
	// depends on it.
	remove = func() { _ = os.RemoveAll(home) }
	for _, v := range homeVars {
		if err := os.Setenv(v[0], filepath.Join(home, filepath.FromSlash(v[1]))); err != nil {
			return remove, jq.Sealed("set "+v[0], err)
		}
	}
	return remove, nil
}

// WithoutAgentEnv returns a copy of env without the variables [ClearAgentEnv]
// unsets.
func WithoutAgentEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, envSep)
		return slices.Contains(agentRelocation, name) || slices.Contains(agentKeys, name)
	})
}

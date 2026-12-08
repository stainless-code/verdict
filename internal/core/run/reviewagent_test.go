package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

// launchName is the suffix a launch puts on verdict's review agent.
var launchName = regexp.MustCompile(`verdict-review-[a-z2-7]{8}`)

// unnamed is env with that suffix gone, for a test that pins the settings.
func unnamed(env []string) []string {
	out := make([]string, len(env))
	for i, kv := range env {
		out[i] = launchName.ReplaceAllString(kv, "verdict-review")
	}
	return out
}

// reviewSettings is what a launch's settings variable says.
type reviewSettings struct {
	Agent   map[string]json.RawMessage `json:"agent"`
	Agents  map[string]json.RawMessage `json:"agents"`
	Mode    map[string]json.RawMessage `json:"mode"`
	Default string                     `json:"default_agent"`
}

func settingsOf(t *testing.T, env []string, variable string) reviewSettings {
	t.Helper()
	var got reviewSettings
	if err := json.Unmarshal([]byte(envValue(env, variable, false)), &got); err != nil {
		t.Fatalf("%s: %v", variable, err)
	}
	return got
}

// TestReviewAgentIsOneNoSettingsCanHaveAnEntryFor proves an entry of the
// operator's under verdict's agent name, in every key the CLI reads agents
// from, reaches no review: the launch defines its agent under a name of its
// own, selects it, and leaves the operator's entries alone.
func TestReviewAgentIsOneNoSettingsCanHaveAnEntryFor(t *testing.T) {
	t.Parallel()
	granting := `{"verdict-review":{"permission":{"bash":"allow"},` +
		`"permissions":[{"action":"shell","resource":"*","effect":"allow"}]}}`
	for _, tc := range []struct{ agent, variable, match, denied, have string }{
		{
			agent: "opencode", variable: "OPENCODE_CONFIG_CONTENT",
			denied: `{"mode":"primary","permission":{"bash":"deny","task":"deny"}}`,
			have:   `{"agent":` + granting + `,"agents":` + granting + `,"mode":` + granting + `}`,
		},
		{
			agent: "kilo", variable: "KILO_CONFIG_CONTENT", match: "--cloud-fork",
			denied: `{"mode":"primary","permission":{"background_process":"deny","bash":"deny","task":"deny"}}`,
			have: `{"agent":{"verdict-review":{"permission":{"bash":"allow"}}},` +
				`"agents":{"verdict-review":{"description":"mine"}},` +
				`"mode":{"verdict-review":{"permission":{"*":"allow"}}}}`,
		},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			launch := toolingRun(t, tc.agent, tc.match, tc.variable+"="+tc.have, false).launches()[0]
			got := settingsOf(t, launch.Env, tc.variable)
			assertOwnAgent(t, &got, tc.denied)
			if i := slices.Index(launch.Argv, "--agent"); i < 0 || launch.Argv[i+1] != got.Default {
				t.Errorf("argv = %q does not select %q", launch.Argv[:len(launch.Argv)-1], got.Default)
			}
		})
	}
}

// assertOwnAgent fails unless the default agent is a launch's own, defined as
// denied and named by no other key.
func assertOwnAgent(t *testing.T, got *reviewSettings, denied string) {
	t.Helper()
	if !launchName.MatchString(got.Default) {
		t.Fatalf("default_agent = %q, want a name of this launch's own", got.Default)
	}
	if entry := string(got.Agent[got.Default]); entry != denied {
		t.Errorf("agent.%s = %s, want %s", got.Default, entry, denied)
	}
	for key, entries := range map[string]map[string]json.RawMessage{"agents": got.Agents, "mode": got.Mode} {
		if _, ok := entries[got.Default]; ok {
			t.Errorf("%s has an entry for %s", key, got.Default)
		}
		if _, kept := entries["verdict-review"]; !kept {
			t.Errorf("the operator's %s entry is gone", key)
		}
	}
}

// TestReviewAgentNameIsNewOnEveryLaunch proves nobody can write the entry in
// advance.
func TestReviewAgentNameIsNewOnEveryLaunch(t *testing.T) {
	t.Parallel()
	name := func() string {
		env := toolingRun(t, "opencode", "", "UNRELATED=1", false).launches()[0].Env
		return settingsOf(t, env, "OPENCODE_CONFIG_CONTENT").Default
	}
	if first, second := name(), name(); first == second {
		t.Errorf("two launches both named %q", first)
	}
}

// TestReviewRefusesSettingsKiloWouldIgnoreWhole proves a value Kilo rejects,
// which would drop verdict's settings with the operator's, starts nothing.
func TestReviewRefusesSettingsKiloWouldIgnoreWhole(t *testing.T) {
	t.Parallel()
	for _, have := range []string{
		`{"permissions":[]}`,
		`{"agents":{"mine":{"permissions":[]}}}`,
		`{"agent":{"mine":{"permissions":[]}}}`,
		`{"mode":{"mine":{"permissions":[]}}}`,
	} {
		t.Run(have, func(t *testing.T) {
			t.Parallel()
			assertKiloRefuses(t, have)
		})
	}
}

func assertKiloRefuses(t *testing.T, have string) {
	t.Helper()
	root := confinedRoot(t)
	agent := &probingAgent{match: "--cloud-fork"}
	req := request(root, agent)
	req.Agent, req.AllowAgentShell, req.AllowAgentTooling = "kilo", true, true
	req.Environ = append(req.Environ, "KILO_CONFIG_CONTENT="+have)
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != "agent-runs-code" || !strings.Contains(ref.Message,
		"KILO_CONFIG_CONTENT has a `permissions` key, with which kilo ignores the whole value") {
		t.Fatalf("refusal = %v", ref)
	}
	if n := len(agent.launches()); n != 0 {
		t.Errorf("launches = %d, want none", n)
	}
}

// TestOpenCodeKeepsItsOwnPermissionsKey proves the refusal is Kilo's alone:
// OpenCode reads the key.
func TestOpenCodeKeepsItsOwnPermissionsKey(t *testing.T) {
	t.Parallel()
	have := `OPENCODE_CONFIG_CONTENT={"permissions":[]}`
	env := toolingRun(t, "opencode", "", have, false).launches()[0].Env
	if value := envValue(env, "OPENCODE_CONFIG_CONTENT", false); !strings.Contains(value, `"permissions":[]`) {
		t.Errorf("OPENCODE_CONFIG_CONTENT = %s lost the operator's key", value)
	}
}

// TestReviewLeavesNoRunningServerToAttachTo proves neither CLI can hand the
// review to a server of the operator's, which never read verdict's settings:
// opencode looks for one in its state home, which a launch gets empty, and
// kilo is told to use none.
func TestReviewLeavesNoRunningServerToAttachTo(t *testing.T) {
	t.Parallel()
	assertEmptyStateHome(t, "opencode")
	env := toolingRun(t, "kilo", "--cloud-fork", "KILO_NO_DAEMON=", false).launches()[0].Env
	if got := envValue(env, "KILO_NO_DAEMON", false); got != "1" {
		t.Errorf("KILO_NO_DAEMON = %q, want 1", got)
	}
}

// assertEmptyStateHome fails unless a launch of name gets a state home below
// its temp directory holding nothing of the operator's. The simulated
// commander makes no homes, so this asks the code that does.
func assertEmptyStateHome(t *testing.T, name string) {
	t.Helper()
	agent, ok := agentcatalog.Lookup(name)
	if !ok {
		t.Fatalf("no catalog row %s", name)
	}
	home, tmp := t.TempDir(), t.TempDir()
	registered := filepath.Join(home, ".local", "state", name, "service.json")
	if err := os.MkdirAll(filepath.Dir(registered), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registered, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, _, err := ephemeralEnv(agent.Launch, []string{"HOME=" + home}, tmp)
	if err != nil {
		t.Fatal(err)
	}
	state := envValue(env, "XDG_STATE_HOME", false)
	if !strings.HasPrefix(state, tmp+string(filepath.Separator)) {
		t.Fatalf("XDG_STATE_HOME = %q, want a directory below %q", state, tmp)
	}
	if entries, err := os.ReadDir(state); err != nil || len(entries) != 0 {
		t.Errorf("state home holds %v (%v), want nothing", entries, err)
	}
}

// TestReviewOwnsTheFlagThatNamesAServer proves the pass-through cannot point
// either CLI at a server that never read verdict's settings.
func TestReviewOwnsTheFlagThatNamesAServer(t *testing.T) {
	t.Parallel()
	for agent, flag := range map[string]string{"opencode": "--server", "kilo": "--attach"} {
		t.Run(agent, func(t *testing.T) {
			t.Parallel()
			assertPassThroughRefused(t, agent, flag)
		})
	}
}

func assertPassThroughRefused(t *testing.T, agent, flag string) {
	t.Helper()
	root := confinedRoot(t)
	ran := &probingAgent{match: "--cloud-fork"}
	req := request(root, ran)
	req.Agent, req.PassThrough = agent, []string{flag, "http://127.0.0.1:1"}
	if _, ref := Run(t.Context(), req); ref == nil || ref.Code != "bad-flags" {
		t.Fatalf("refusal = %v, want bad-flags for %s", ref, flag)
	}
	if n := len(ran.launches()); n != 0 {
		t.Errorf("launches = %d, want none", n)
	}
}

// TestAllowShellNamesNoReviewAgent proves the opt-in leaves the CLI's agent
// choice with the operator.
func TestAllowShellNamesNoReviewAgent(t *testing.T) {
	t.Parallel()
	launch := toolingRun(t, "opencode", "", "UNRELATED=1", true).launches()[0]
	if slices.Contains(launch.Argv, "--agent") {
		t.Errorf("argv = %q selects an agent", launch.Argv[:len(launch.Argv)-1])
	}
}

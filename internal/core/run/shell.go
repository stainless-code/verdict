package run

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

// flagAllowAgentShell is the flag that accepts a model with a shell.
const flagAllowAgentShell = "--allow-agent-shell"

// goosLinux is the one platform where a row's own sandbox gives way to
// verdict's.
const goosLinux = "linux"

// reviewAgentIDLen is how many random characters end a review agent's name.
const reviewAgentIDLen = 8

// settleShell decides what a review does about a model that can run commands
// ([agentcatalog.Shell]): without --allow-agent-shell it refuses, before
// anything starts, a row that cannot deny the shell; a render starts nothing.
// --allow-shell already hands the agent a shell, so it implies that opt-in and
// the settings that deny the shell go with the flags that do.
func (st *state) settleShell(def *agentcatalog.Launch) *core.RefusalError {
	if st.req.AllowShell {
		def.Shell.ConfigVar = ""
		return nil
	}
	if st.req.Print {
		return nil
	}
	def.Shell.NameAgent(strings.ToLower(rand.Text()[:reviewAgentIDLen]))
	why := shellRefusal(def)
	switch {
	case why == "":
		return nil
	case st.req.AllowAgentShell:
		st.warn(fmt.Sprintf("%s: agent '%s' %s — a prompt-injected diff can make it run commands",
			flagAllowAgentShell, def.Name, why))
		return nil
	}
	return st.refuse(codeAgentHasShell, fmt.Sprintf("agent '%s' %s; a review runs no command its model writes",
		def.Name, why))
}

// shellRefusal says why a review needs the opt-in for def's shell, to follow
// its name, and "" when it needs none.
func shellRefusal(def *agentcatalog.Launch) string {
	if def.Source == agentSourcePrefs && def.Shell.Posture != agentcatalog.ShellNone {
		return `is defined in your settings without shell "none", so nothing says its model has no shell`
	}
	return def.Shell.Refusal()
}

// alsoHasShell is what the tooling refusal adds for a row that needs both
// opt-ins, on a verb that has them: one refusal names both.
func (st *state) alsoHasShell(def *agentcatalog.Launch) string {
	if !st.req.UnsandboxedOptOut || st.req.AllowShell || st.req.AllowAgentShell || shellRefusal(def) == "" {
		return ""
	}
	return " (its model also has a shell a review cannot deny, which needs " + flagAllowAgentShell + ")"
}

// settingsOver is the JSON object value with over's settings merged on it:
// where both hold an object under a key, over's members replace members of the
// same name, and everything else of over replaces what value held.
func settingsOver(value, over string) (string, error) {
	settings, err := settingsObject(value)
	if err != nil {
		return "", err
	}
	added, err := settingsObject(over)
	if err != nil {
		return "", err
	}
	for key, raw := range added {
		if settings[key], err = overMember(settings[key], raw); err != nil {
			return "", err
		}
	}
	out, err := jq.Marshal(settings)
	if err != nil {
		return "", jq.Sealed("encode it", err)
	}
	return string(out), nil
}

// overMember is over's member merged on have where both are objects, and
// over's alone otherwise.
func overMember(have, over json.RawMessage) (json.RawMessage, error) {
	if !isObject(have) || !isObject(over) {
		return over, nil
	}
	return mergeMembers(have, over)
}

func isObject(raw json.RawMessage) bool {
	return strings.HasPrefix(strings.TrimSpace(string(raw)), "{")
}

func mergeMembers(have, over json.RawMessage) (json.RawMessage, error) {
	members, err := settingsObject(string(have))
	if err != nil {
		return nil, err
	}
	added, err := settingsObject(string(over))
	if err != nil {
		return nil, err
	}
	maps.Copy(members, added)
	out, err := jq.Marshal(members)
	if err != nil {
		return nil, jq.Sealed("encode it", err)
	}
	return out, nil
}

// sandboxArgs gives a row that brings its own sandbox to verdict's, where the
// two would otherwise be a choice: on Linux its own is turned off (BoxedArgs)
// and verdict's confines it like every other row. macOS cannot nest them and
// keeps the row's, and so does --allow-unsandboxed-review.
func (st *state) sandboxArgs(def *agentcatalog.Launch) {
	if len(def.BoxedArgs) == 0 || runtime.GOOS != goosLinux || st.req.AllowUnsandboxedReview {
		return
	}
	def.SnapshotWriteArgs, def.Confinement = def.BoxedArgs, ""
}

// rejectedKey refuses a settings value holding key, at the top or on an agent
// under any of the names agents are read from: the CLI would ignore the whole
// value, verdict's settings in it included.
func rejectedKey(value, variable, key, agent string) error {
	if key == "" {
		return nil
	}
	settings, err := settingsObject(value)
	if err != nil {
		return err
	}
	if holdsRejected(settings, key) {
		return jq.NewErrf("%s has a `%s` key, with which %s ignores the whole value", variable, key, agent)
	}
	return nil
}

func holdsRejected(settings map[string]json.RawMessage, key string) bool {
	if _, ok := settings[key]; ok {
		return true
	}
	return slices.ContainsFunc([]string{"agent", "agents", "mode"}, func(from string) bool {
		return anAgentHolds(settings[from], key)
	})
}

// anAgentHolds reports whether any entry of agents has key. A value that is not
// an object of objects holds no agent's key.
func anAgentHolds(agents json.RawMessage, key string) bool {
	var entries map[string]map[string]json.RawMessage
	if json.Unmarshal(agents, &entries) != nil {
		return false
	}
	for _, entry := range entries {
		if _, ok := entry[key]; ok {
			return true
		}
	}
	return false
}

package run

import (
	"cmp"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

// settleTooling decides what a review does about the tooling def's CLI starts
// by itself ([agentcatalog.Tooling]). With the shell denied it refuses, before
// anything starts, a CLI whose switch cannot be set over the operator's
// environment, and, without --allow-agent-tooling, one whose tooling nothing
// turns off; a render starts nothing. --allow-shell already lets the agent run
// code from the tree, so it implies that opt-in and the tooling switches go
// with the shell denial.
func (st *state) settleTooling(def *agentcatalog.Launch) *core.RefusalError {
	if st.req.AllowShell {
		def.Tooling.Env, def.Tooling.ConfigVar = nil, ""
		return nil
	}
	if st.req.Print {
		return nil
	}
	if _, err := toolingEnv(st.childEnv(), def); err != nil {
		return st.refuseTooling(def, "cannot have its tooling turned off: "+err.Error())
	}
	why := def.Tooling.Refusal()
	if def.Source == agentSourcePrefs {
		why = "is defined in your settings, so nothing says what tooling it starts by itself"
	}
	switch {
	case why == "":
		return nil
	case st.req.AllowAgentTooling:
		st.warn(fmt.Sprintf("%s: agent '%s' %s — it may run code from the reviewed tree", flagAllowTooling, def.Name, why))
		return nil
	}
	return st.refuseTooling(def, why)
}

// flagAllowTooling is the flag that accepts a row's own tooling.
const flagAllowTooling = "--allow-agent-tooling"

func (st *state) refuseTooling(def *agentcatalog.Launch, why string) *core.RefusalError {
	return st.refuse(codeAgentRunsCode, fmt.Sprintf(
		"agent '%s' %s; a review with the shell denied starts no tooling that runs code from the reviewed tree%s",
		def.Name, why, st.alsoHasShell(def)))
}

// toolingEnv is the environment that keeps def's CLI from starting tooling of
// its own, and from giving its model a shell where only settings can deny one,
// over the environment env it would otherwise get.
func toolingEnv(env []string, def *agentcatalog.Launch) ([]string, error) {
	out := slices.Clone(def.Tooling.Env)
	name := cmp.Or(def.Tooling.ConfigVar, def.Shell.ConfigVar)
	if name == "" {
		return out, nil
	}
	have := envValue(env, name, runtime.GOOS == "windows")
	value, err := settingsOff(have, def.Tooling.ConfigFalse)
	if err == nil && def.Shell.ConfigVar != "" {
		if err := ownedWhole(have, name, def.Name, def.Shell.SkipsWhole); err != nil {
			return nil, err
		}
		value, err = settingsOver(value, def.Shell.LaunchConfig())
	}
	if err != nil {
		return nil, jq.NewErrf("%s must be a JSON object for a review to turn off %s in it (%v)",
			name, def.Tooling.Off, err)
	}
	return append(out, name+"="+value), nil
}

// envValue is the value a child reads for name: the last entry's, whatever
// its case where the platform reads names that way.
func envValue(env []string, name string, anyCase bool) string {
	for _, kv := range slices.Backward(env) {
		key, value, ok := strings.Cut(kv, "=")
		if ok && (key == name || anyCase && strings.EqualFold(key, name)) {
			return value
		}
	}
	return ""
}

// settingsObject reads one JSON object of settings, empty for a blank value.
func settingsObject(value string) (map[string]json.RawMessage, error) {
	settings := map[string]json.RawMessage{}
	if strings.TrimSpace(value) == "" {
		return settings, nil
	}
	if err := json.Unmarshal([]byte(value), &settings); err != nil {
		return nil, jq.Sealed("parse it", err)
	}
	if settings == nil {
		return nil, jq.NewErrf("it is null")
	}
	return settings, nil
}

// settingsOff is the JSON object value with every key in off set to false and
// the rest kept as they were.
func settingsOff(value string, off []string) (string, error) {
	settings, err := settingsObject(value)
	if err != nil {
		return "", err
	}
	for _, key := range off {
		settings[key] = json.RawMessage("false")
	}
	out, err := jq.Marshal(settings)
	if err != nil {
		return "", jq.Sealed("encode it", err)
	}
	return string(out), nil
}

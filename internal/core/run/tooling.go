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

func (st *state) settleTooling(def *agentcatalog.Launch) *core.RefusalError {
	if st.req.AllowShell {
		def.Tooling.Env, def.Tooling.ConfigVar = nil, ""
		return nil
	}
	if st.req.Print {
		return nil
	}
	if _, err := toolingEnv(st.childEnv(), def, ""); err != nil {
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
		st.warn(fmt.Sprintf("%s: agent '%s' %s — it may run code from the reviewed tree, or use your MCP servers",
			flagAllowTooling, def.Name, why))
		return nil
	}
	return st.refuseTooling(def, why)
}

const flagAllowTooling = "--allow-agent-tooling"

func (st *state) refuseTooling(def *agentcatalog.Launch, why string) *core.RefusalError {
	return st.refuse(codeAgentRunsCode, fmt.Sprintf(
		"agent '%s' %s; a review with the shell denied starts no tooling that runs code from the reviewed tree, "+
			"and gives its model no MCP tool of yours%s",
		def.Name, why, st.alsoHasShell(def)))
}

func toolingEnv(env []string, def *agentcatalog.Launch, answer string) ([]string, error) {
	out := slices.Clone(def.Tooling.Env)
	name := cmp.Or(def.Tooling.ConfigVar, def.Shell.ConfigVar)
	if name == "" {
		return out, nil
	}
	have := envValue(env, name, runtime.GOOS == goosWindows)
	value, err := settingsOff(have, def.Tooling.ConfigFalse)
	if err == nil && def.Shell.ConfigVar != "" {
		if err := ownedWhole(have, name, def.Name, def.Shell.SkipsWhole); err != nil {
			return nil, err
		}
		value, err = settingsOver(value, def.Shell.LaunchConfig(answer))
	}
	if err != nil {
		return nil, jq.NewErrf("%s must be a JSON object for a review to turn off %s in it (%v)",
			name, def.Tooling.Off, err)
	}
	return append(out, name+"="+value), nil
}

func envValue(env []string, name string, anyCase bool) string {
	for _, kv := range slices.Backward(env) {
		key, value, ok := strings.Cut(kv, "=")
		if ok && (key == name || anyCase && strings.EqualFold(key, name)) {
			return value
		}
	}
	return ""
}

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

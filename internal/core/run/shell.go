package run

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"runtime"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const flagAllowAgentShell = "--allow-agent-shell"

const goosLinux = "linux"

const reviewAgentIDLen = 8

func (st *state) settleShell(def *agentcatalog.Launch) *core.RefusalError {
	if st.req.AllowShell {
		def.Shell.ConfigVar = ""
		if !st.req.Print {
			st.warn(fmt.Sprintf("%s: agent '%s' has all its own tools, and can write its whole review copy", flagAllowShell, def.Name))
		}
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

func shellRefusal(def *agentcatalog.Launch) string {
	if def.Source == agentSourcePrefs && def.Shell.Posture != agentcatalog.ShellNone {
		return `is defined in your settings without shell "none", so nothing says its model has no shell`
	}
	return def.Shell.Refusal()
}

func (st *state) alsoHasShell(def *agentcatalog.Launch) string {
	if st.req.AllowShell || st.req.AllowAgentShell || shellRefusal(def) == "" {
		return ""
	}
	return " (its model also has a shell a review cannot deny, which needs " + flagAllowAgentShell + ")"
}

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

func (st *state) sandboxArgs(def *agentcatalog.Launch) {
	if len(def.BoxedArgs) == 0 || runtime.GOOS != goosLinux || st.req.AllowUnsandboxedReview {
		return
	}
	def.SnapshotWriteArgs, def.Confinement = def.BoxedArgs, ""
}

func ownedWhole(value, variable, agent string, whole bool) error {
	if !whole || strings.TrimSpace(value) == "" {
		return nil
	}
	return jq.NewErrf("%s is set, and %s skips the whole value when any part of it is invalid, "+
		"verdict's denial included; unset it for the review", variable, agent)
}

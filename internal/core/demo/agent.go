package democore

import (
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
)

var agentPreference = []string{
	"claude", "codex", "opencode", "pi", "cursor", "gemini", "qwen",
	"goose", "amp", "droid", "kimi", "kiro", "crush", "copilot",
}

var guideAgents = []string{"claude", "opencode", "pi", "qwen"}

const msgNoAgent = "no coding agent CLI the demo can pick found on PATH — install one and re-run"

func detectAgent(look func(string) (string, error)) (agentcatalog.Launch, bool) {
	candidates := agentCandidates()
	for i := range candidates {
		if _, err := look(candidates[i].Binary); err == nil {
			return candidates[i], true
		}
	}
	return agentcatalog.Launch{}, false
}

func agentCandidates() []agentcatalog.Launch {
	out := make([]agentcatalog.Launch, 0, len(agentPreference))
	taken := make(map[string]bool, len(agentPreference))
	for _, name := range agentPreference {
		if row, ok := runnableRow(name); ok {
			out = append(out, row)
			taken[name] = true
		}
	}
	for _, row := range agentcatalog.All() {
		if taken[row.Name] || !autoRunnable(row) {
			continue
		}
		out = append(out, *row.Launch)
		taken[row.Name] = true
	}
	return out
}

func runnableRow(name string) (agentcatalog.Launch, bool) {
	row, ok := agentcatalog.Lookup(name)
	if !ok || !autoRunnable(row) {
		return agentcatalog.Launch{}, false
	}
	return *row.Launch, true
}

func autoRunnable(row agentcatalog.Agent) bool {
	return row.Launch != nil && row.Launch.LaunchWarning == "" && len(row.Launch.ProbeArgs) == 0 &&
		row.Launch.Tooling.Refusal() == "" && row.Launch.Shell.Refusal() == ""
}

func noAgentRefusal() *core.RefusalError {
	return &core.RefusalError{
		Code:    codeAgentMissing,
		Message: core.Msgf(msgNoAgent+"\ntry: %s, or pass --agent <name>", guideLine()),
	}
}

func guideLine() string {
	names := make([]string, 0, len(guideAgents))
	names = append(names, guideLabel(guideAgents[0], true))
	for _, name := range guideAgents[1:] {
		names = append(names, guideLabel(name, false))
	}
	return strings.Join(names[:len(names)-1], ", ") + ", or " + names[len(names)-1]
}

func guideLabel(name string, withInstall bool) string {
	if !withInstall {
		return name
	}
	if row, ok := agentcatalog.Lookup(name); ok && row.Launch != nil && row.Launch.Install != "" {
		return name + " (`" + row.Launch.Install + "`)"
	}
	return name
}

package agentcatalog

import (
	"strconv"
	"strings"
)

// What a review launch leaves a row's model able to run.
const (
	// ShellNone is a launch that denies the model every command-running tool
	// of the CLI's own.
	ShellNone = "none"
	// ShellConfined is a shell whose commands run in an OS sandbox.
	ShellConfined = "confined"
	// ShellUnrestricted is a shell nothing verdict sets is verified to deny.
	ShellUnrestricted = "unrestricted"
)

// Shell is one row's declaration, read from the doc or source Citation names.
// A flag that denies the shell is part of the row's DiscoveryArgs, which
// --allow-shell drops.
type Shell struct {
	Posture    string
	Citation   string
	ConfigVar  string
	Config     string
	Agent      string
	SkipsWhole bool
}

// NameAgent gives the launch's agent a name no settings can hold an entry
// for. A CLI ranks some entries over ConfigVar's, such as a managed file or
// another key naming the same agent, so under a name known in advance one of
// them could give the agent its shell back. id is new on every launch.
func (s *Shell) NameAgent(id string) {
	if s.ConfigVar != "" {
		s.Agent = reviewAgentName + "-" + id
	}
}

// LaunchConfig is Config with the agent under the launch's name, which may
// write below answer alone, a path of the review copy.
func (s *Shell) LaunchConfig(answer string) string {
	config := strings.ReplaceAll(s.Config, placeholderAnswer, answer)
	if s.Agent == "" {
		return config
	}
	return strings.ReplaceAll(config, strconv.Quote(reviewAgentName), strconv.Quote(s.Agent))
}

// AgentArgs selects the agent on the command line, which no settings file's
// default outranks.
func (s *Shell) AgentArgs() []string {
	if s.Agent == "" {
		return nil
	}
	return []string{flagAgentName, s.Agent}
}

// Refusal says why a review may not start this CLI without the opt-in, to
// follow its name, and "" when it may.
func (s *Shell) Refusal() string {
	switch s.Posture {
	case ShellNone:
		return ""
	case ShellConfined:
		return "runs the commands its model writes in a sandbox, which confines them and does not deny them"
	case ShellUnrestricted:
		return "gives its model a shell, and nothing verdict can set is verified to deny it"
	}
	return "says nothing about what its model can run"
}

func noShell(citation string) Shell   { return Shell{Posture: ShellNone, Citation: citation} }
func openShell(citation string) Shell { return Shell{Posture: ShellUnrestricted, Citation: citation} }

func boundedShell(citation string) Shell { return Shell{Posture: ShellConfined, Citation: citation} }

const (
	reviewAgentName = "verdict-review"
	// placeholderAnswer stands for the folder a launch writes its answer to.
	placeholderAnswer = "{answer}"
)

// readAndEdit is the permission set of opencode and its fork kilo. It
// names what a review needs and denies the rest, because the rest
// changes with every version and hides behind other tools: opencode
// 2.6.7 offers `execute`, which fetches any address and starts a session
// under an agent that has a shell. The last match wins, so the order is
// part of the meaning. An .env file stays unread, which is the CLIs' own
// default for a run nobody watches. It writes its answer and nothing else.
const readAndEdit = `{"*":"deny","edit":{"*":"deny","` + placeholderAnswer + `/*":"allow"},"glob":"allow","grep":"allow","list":"allow",` +
	`"read":{"*":"allow","*.env":"deny","*.env.*":"deny","*.env.example":"allow"},"skill":"allow"}`

func noShellAgent(citation, variable string) Shell {
	return Shell{
		Posture: ShellNone, Citation: citation, ConfigVar: variable,
		Config: `{"agent":{"` + reviewAgentName + `":{"mode":"primary","permission":` + readAndEdit +
			`}},"default_agent":"` + reviewAgentName + `"}`,
	}
}

func kiloShell() Shell {
	shell := noShellAgent("https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/config/config.ts",
		"KILO_CONFIG_CONTENT")
	shell.SkipsWhole = true
	return shell
}

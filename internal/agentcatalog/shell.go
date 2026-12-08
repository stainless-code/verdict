package agentcatalog

// A review reads a tree nobody vouches for, and a model that can run commands
// can be asked by that tree to run them (STA-591). Every launch row says what
// a review leaves its model able to run, and a row that cannot deny it, or
// says nothing, reviews only on the operator's opt-in. A confined shell is not
// a denied one: what the sandbox lets the command read, the review can repeat.
//
// "None" covers the CLI's own tools, its subagents' included. Tools that come
// from MCP servers or plugins in the operator's own configuration stay theirs.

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
	// Posture is ShellNone, ShellConfined, or ShellUnrestricted.
	Posture string
	// Citation is empty only on a row nobody has read.
	Citation string
	// ConfigVar names the variable whose value is a JSON object of the CLI's
	// settings, ranked over its settings files, for a CLI no flag can deny a
	// shell. A review merges Config into it and keeps the operator's other
	// settings. --allow-shell leaves the variable alone.
	ConfigVar string
	Config    string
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

// reviewAgentName is the agent verdict defines for a review in a CLI whose
// permissions are per agent. Under a name of its own, no rule the operator
// wrote for another agent is merged after verdict's.
const reviewAgentName = "verdict-review"

// noShellAgent is a CLI denied its shell by an agent verdict defines and makes
// the default, with denied as that agent's permission table.
func noShellAgent(citation, variable, denied string) Shell {
	return Shell{
		Posture: ShellNone, Citation: citation, ConfigVar: variable,
		Config: `{"agent":{"` + reviewAgentName + `":{"mode":"primary","permission":` + denied +
			`}},"default_agent":"` + reviewAgentName + `"}`,
	}
}

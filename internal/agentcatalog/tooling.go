package agentcatalog

import "slices"

// With the shell denied, a review starts no tooling of an agent's own that
// runs code from the reviewed tree (STA-588): a language server when it reads
// or edits a file, which runs the project's own build scripts, macros, and
// configured plugins; formatters and linters run on edit; dependency
// installs, bootstraps, and hooks; test runners nobody asked for. Every
// launch row says which of these it does, and a row that says nothing reviews
// only on the operator's opt-in.
//
// A switch turns off that tooling and nothing else: never one that also drops
// the operator's own plugins, commands, or sign-ins.

// Tooling is what one CLI starts by itself over the tree it reviews, read
// from the doc or source Citation names. Runs and Unverified refuse the
// review; with neither, the row starts nothing, or its switches turn off
// what Off names.
type Tooling struct {
	// Citation is empty only on a row nobody has read, which refuses.
	Citation string
	// Runs is what the CLI starts that no switch turns off.
	Runs string
	// Unverified is why nobody can tell what the CLI starts.
	Unverified string
	// Off is what the switches below turn off, "" when it starts nothing.
	Off string
	// ConfigVar names the variable whose value is a JSON object of the
	// CLI's settings, ranked over its settings files. A review sets
	// ConfigFalse's keys to false in it and keeps the operator's other keys.
	ConfigVar string
	// Env is the NAME=value switches a review sets over the operator's.
	Env []string
	// ConfigFalse is the keys a review turns off in ConfigVar.
	ConfigFalse []string
	// Args are the switches among the row's own shell denial and write
	// grant, which --allow-shell and an operator's grant already govern.
	Args []string
}

// Refusal says why a review with the shell denied may not start this CLI,
// to follow its name, and "" when it may.
func (t *Tooling) Refusal() string {
	switch {
	case t.Citation == "":
		return "says nothing about the tooling it starts by itself"
	case t.Runs != "":
		return "starts " + t.Runs + ", and no switch turns that off"
	case t.Unverified != "":
		return "may start tooling of its own: " + t.Unverified
	}
	return ""
}

func (t *Tooling) clone() Tooling {
	out := *t
	out.Env = slices.Clone(t.Env)
	out.ConfigFalse = slices.Clone(t.ConfigFalse)
	out.Args = slices.Clone(t.Args)
	return out
}

// startsNone is a row whose CLI starts no tooling over the tree by itself.
func startsNone(citation string) Tooling { return Tooling{Citation: citation} }

// startsUnstoppably is a row whose CLI starts what and has no switch for it.
func startsUnstoppably(citation, what string) Tooling {
	return Tooling{Citation: citation, Runs: what}
}

// closedSource is a row nobody can check: citation is the documentation read.
func closedSource(citation string) Tooling {
	return Tooling{Citation: citation, Unverified: "its source is closed, and nothing read says what it starts or how to stop it"}
}

// The keys opencode and its fork turn off.
var formattersAndServers = []string{"formatter", "lsp"}

const offFormattersAndServers = "formatters and language servers"

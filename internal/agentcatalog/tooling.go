package agentcatalog

import "slices"

// Tooling is what one CLI starts by itself over the tree it reviews, read
// from the doc or source Citation names. Runs and Unverified refuse the
// review; with neither, the row starts nothing, or its switches turn off
// what Off names.
type Tooling struct {
	Citation    string
	Runs        string
	Unverified  string
	Off         string
	ConfigVar   string
	Env         []string
	ConfigFalse []string
	Args        []string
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

func startsNone(citation string) Tooling { return Tooling{Citation: citation} }

func startsUnstoppably(citation, what string) Tooling {
	return Tooling{Citation: citation, Runs: what}
}

func closedSource(citation string) Tooling {
	return Tooling{Citation: citation, Unverified: "its source is closed, and nothing read says what it starts or how to stop it"}
}

var formattersAndServers = []string{"formatter", "lsp"}

const offFormattersAndServers = "formatters and language servers"

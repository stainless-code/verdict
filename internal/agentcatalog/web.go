package agentcatalog

// Web is what keeps a review's model off the web, read from the doc or source
// Citation names. A search query or a fetched address can carry repository
// text out, and the sandbox confines the network to the model's hosts on Linux
// alone.
type Web struct {
	Citation string
	// Denial is the argument or setting of a review launch that leaves the
	// model no tool to search or fetch with.
	Denial string
	// None says that the CLI has no such tool of its own.
	None bool
}

// Reach says how a review's model could still reach the web by itself,
// to follow the CLI's name, and "" when it cannot. A shell reaches it
// whatever else is denied, so such a row answers through
// [Shell.Refusal].
func (l *Launch) Reach() string {
	switch {
	case l.Shell.Posture != ShellNone:
		return "reaches it through its shell"
	case l.Web.Citation == "":
		return "says nothing about its web tools"
	case l.Web.Denial == "" && !l.Web.None:
		return "has web tools, and nothing verdict sets is verified to deny them"
	}
	return ""
}

func webDenied(citation, denial string) Web { return Web{Citation: citation, Denial: denial} }
func webNone(citation string) Web           { return Web{Citation: citation, None: true} }
func webUnknown(citation string) Web        { return Web{Citation: citation} }

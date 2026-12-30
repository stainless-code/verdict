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

// MCPOff turns off the MCP servers of the operator's own settings, one by one,
// for a CLI that has no switch for all of them: Flag takes their names from
// File, below the home directory.
type MCPOff struct {
	File     string
	Flag     string
	Citation string
}

// OwnBox is what a CLI's own OS sandbox on Linux needs in a folder that it may
// not write. Mounts are the names it mounts over there, and creates if they are
// missing. Check are arguments that start that sandbox without a model.
type OwnBox struct {
	Citation string
	Mounts   []string
	Check    []string
}

// grokTools are the only tools of its own that grok offers a review.
const grokTools = "--tools=read_file,list_dir,grep,search_replace,write,todo_write"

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

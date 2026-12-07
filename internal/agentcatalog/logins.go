package agentcatalog

import "slices"

// Logins is where an agent keeps credentials in files: its sign-in, API
// keys it saves, and MCP tokens. Verdict's sandbox hides every row's Files
// from every launch but the row's own, which reads them as it would outside —
// unless the row signs in from a copy verdict makes (StateEphemeral), whose
// originals stay hidden from it too. Exactly one of Files, None, and
// Unverified is set.
type Logins struct {
	// None says why no login of this row is a file.
	None string
	// Unverified says why no file could be established either way: nothing
	// of this row's is hidden, and the manual says so.
	Unverified string
	// Citation is the source, shipped build, or doc that names Files.
	Citation string
	// Files are home-relative paths in slash form; a directory is hidden
	// whole.
	Files []string
	// Moved are the variables that relocate Files.
	Moved []LoginVar
}

// LoginVar is a variable that relocates logins: with an absolute value, a
// file at or below Root is found below the value instead, under To. An empty
// Root is HOME.
type LoginVar struct {
	Name, Root, To string
	// Database marks a value that names a database file: its directory is
	// hidden, since the journal and log sit beside it.
	Database bool
}

func cloneLogins(logins *Logins) *Logins {
	if logins == nil {
		return nil
	}
	v := *logins
	v.Files = slices.Clone(v.Files)
	v.Moved = slices.Clone(v.Moved)
	return &v
}

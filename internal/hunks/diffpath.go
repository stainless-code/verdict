package hunks

import (
	"slices"
	"strconv"
	"strings"
)

const gitQuote = "\""

// Names are what a file section calls its file, before the change and after it.
type Names struct {
	Old, New string
	// Also are the further names the file may have, when nothing in the section
	// settles which one it is. Whoever withholds a file by its name withholds it
	// for any of these.
	Also []string
}

// All are the names, each once.
func (n *Names) All() []string {
	var out []string
	for _, name := range slices.Concat([]string{n.New, n.Old}, n.Also) {
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// SectionNames reads the names of one file section.
func SectionNames(section string) Names {
	var scan nameScan
	for line := range strings.Lines(section) {
		if !scan.read(strings.TrimSuffix(line, newline)) {
			break
		}
	}
	return scan.names()
}

// nameScan reads the lines of a section up to its first hunk.
//
// The `diff --git` line has the two names side by side. Git C-quotes one that
// holds a quote, a backslash, a control byte or (with core.quotePath=true) a
// non-ASCII byte, but not one with a space, so a folder whose name ends in " b"
// reads like the place where the second name begins. One name twice is a file
// that was not renamed. For any other, git writes the names on lines of their
// own: `rename from` and `rename to`, the same for copies, `---` and `+++`.
type nameScan struct {
	old, new         string
	splits           []string
	oldSure, newSure bool
	open             bool
}

// read reports whether the next line can still hold a name.
func (n *nameScan) read(line string) bool {
	if !n.open {
		n.open = true
		n.header(line)
		return true
	}
	if strings.HasPrefix(line, "@@") {
		return false
	}
	verb, name, _ := strings.Cut(line, " ")
	switch verb {
	case "rename", "copy":
		n.moved(name)
	case "---":
		n.side(name, "a/", &n.old, &n.oldSure)
	case "+++":
		n.side(name, "b/", &n.new, &n.newSure)
	}
	return true
}

func (n *nameScan) moved(name string) {
	if from, ok := strings.CutPrefix(name, "from "); ok {
		n.old, n.oldSure = UnquotePath(from), true
	}
	if to, ok := strings.CutPrefix(name, "to "); ok {
		n.new, n.newSure = UnquotePath(to), true
	}
}

// side reads `---` or `+++`. Git ends a name that has a space with a tab.
func (n *nameScan) side(token, prefix string, name *string, sure *bool) {
	path := UnquotePath(strings.TrimSuffix(token, "\t"))
	if *sure || path == devNullPath {
		return
	}
	*name, *sure = stripGitPrefix(path, prefix), true
}

func (n *nameScan) names() Names {
	out := Names{Old: n.old, New: n.new}
	if !n.oldSure || !n.newSure {
		out.Also = n.splits
	}
	return out
}

func (n *nameScan) header(line string) {
	rest, ok := strings.CutPrefix(line, diffGitPrefix)
	if !ok {
		return
	}
	n.oldSure, n.newSure = true, true
	if path, ok := sameTwice(rest); ok {
		n.old, n.new = path, path
		return
	}
	first, second := cutNames(rest)
	n.old, n.new = stripGitPrefix(UnquotePath(first), "a/"), stripGitPrefix(UnquotePath(second), "b/")
	const next = " b/"
	if strings.Contains(rest, gitQuote) || strings.Count(rest, next) < 2 {
		return
	}
	n.oldSure, n.newSure = false, false
	for at := range rest {
		if strings.HasPrefix(rest[at:], next) {
			n.splits = append(n.splits, stripGitPrefix(rest[:at], "a/"), rest[at+len(next):])
		}
	}
}

// cutNames cuts the two names of a header apart, at the last " b/" when neither
// is quoted.
func cutNames(rest string) (first, second string) {
	if token, after, quoted := cutGitPath(rest); quoted {
		after = strings.TrimSpace(after)
		if second, _, quoted := cutGitPath(after); quoted {
			return token, second
		}
		return token, after
	}
	if at := strings.Index(rest, " "+gitQuote); at >= 0 {
		return rest[:at], rest[at+1:]
	}
	if at := strings.LastIndex(rest, " b/"); at >= 0 {
		return rest[:at], rest[at+1:]
	}
	return rest, ""
}

// sameTwice is P of "a/P b/P".
func sameTwice(names string) (path string, ok bool) {
	const prefix = "a/"
	half := len(names) / len(prefix)
	if len(names)%len(prefix) == 0 || half < len(prefix) || names[half] != ' ' {
		return "", false
	}
	path, ok = strings.CutPrefix(names[:half], prefix)
	return path, ok && names[half+1:] == "b/"+path
}

func cutGitPath(s string) (token, rest string, quoted bool) {
	if s == "" {
		return "", "", false
	}
	if !strings.HasPrefix(s, gitQuote) {
		if idx := strings.IndexAny(s, " \t"); idx >= 0 {
			return s[:idx], s[idx+1:], false
		}
		return s, "", false
	}
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return s[:i+1], s[i+1:], true
		}
	}
	return s, "", true
}

func unquoteGitPath(token string) string {
	if len(token) < 2 || token[0] != '"' || token[len(token)-1] != '"' {
		return token
	}
	if unquoted, err := strconv.Unquote(token); err == nil {
		return unquoted
	}
	return token[1 : len(token)-1]
}

// UnquotePath decodes a standalone git path (for example a `rename to` line).
func UnquotePath(s string) string { return unquoteGitPath(s) }

func stripGitPrefix(path, prefix string) string {
	if after, ok := strings.CutPrefix(path, prefix); ok {
		return after
	}
	return path
}

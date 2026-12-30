package hunks

import (
	"strconv"
	"strings"
)

const gitQuote = "\""

// HeaderPaths parses one `diff --git` header into its old and new paths.
// Git C-quotes a path that carries a quote, backslash, control byte, or (with
// core.quotePath=true) a non-ASCII byte: `diff --git "a/h\303\251llo" "b/…"`.
// Quoted tokens decode in pairs. The unquoted form has no delimiter, because a
// path may hold " b/" itself: one name twice is a file that was not renamed,
// and for any other the last " b/" is a guess that [SectionPaths] does without.
func HeaderPaths(line string) (oldPath, newPath string) {
	rest, ok := strings.CutPrefix(line, "diff --git ")
	if !ok {
		return "", ""
	}
	if token, after, quoted := cutGitPath(rest); quoted {
		oldPath = stripGitPrefix(unquoteGitPath(token), "a/")
		after = strings.TrimLeft(after, " \t")
		if strings.HasPrefix(after, gitQuote) {
			token, _, _ := cutGitPath(after)
			return oldPath, stripGitPrefix(unquoteGitPath(token), "b/")
		}
		return oldPath, stripGitPrefix(strings.TrimSpace(after), "b/")
	}
	if path, ok := sameTwice(rest); ok {
		return path, path
	}
	if before, after, ok := strings.CutLast(rest, " b/"); ok {
		return stripGitPrefix(before, "a/"), after
	}
	return stripGitPrefix(rest, "a/"), ""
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

// SectionPaths is [HeaderPaths] for a whole file section, where git writes the
// two names of a renamed or copied file on lines of their own.
func SectionPaths(section string) (oldPath, newPath string) {
	header, rest, _ := strings.Cut(section, newline)
	oldPath, newPath = HeaderPaths(header)
	about, _, _ := strings.Cut(newline+rest, newline+"@@")
	about, _, _ = strings.Cut(about, newline+"--- ")
	for _, verb := range []string{"rename ", "copy "} {
		if from, ok := namedAfter(about, verb+"from "); ok {
			oldPath = from
		}
		if to, ok := namedAfter(about, verb+"to "); ok {
			newPath = to
		}
	}
	return oldPath, newPath
}

func namedAfter(about, words string) (path string, ok bool) {
	_, path, ok = strings.Cut(about, newline+words)
	path, _, _ = strings.Cut(path, newline)
	return UnquotePath(path), ok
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

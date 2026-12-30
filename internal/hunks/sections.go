package hunks

import "strings"

// Sections splits diffText at its `diff --git` headers: the bytes before the
// first header (git writes none for an ordinary diff, but a hand-made or
// combined one may), then one string per file section, each holding exactly the
// lines the diff gave it. Joining the preamble and every section in the input
// order reproduces diffText byte for byte, which is what lets a chunked bundle
// carry the same sections in another order without losing a hunk.
func Sections(diffText string) (preamble string, sections []string) {
	if diffText == "" {
		return "", nil
	}
	var split sectionSplit
	for line := range strings.SplitAfterSeq(diffText, newline) {
		split.line(line)
	}
	return split.done()
}

type sectionSplit struct {
	before   strings.Builder
	current  strings.Builder
	sections []string
	open     bool
}

func (s *sectionSplit) line(line string) {
	switch {
	case line == "":
	case strings.HasPrefix(line, diffGitPrefix):
		s.close()
		s.open = true
		s.current.WriteString(line)
	case s.open:
		s.current.WriteString(line)
	default:
		s.before.WriteString(line)
	}
}

func (s *sectionSplit) close() {
	if s.open {
		s.sections = append(s.sections, s.current.String())
		s.current.Reset()
	}
	s.open = false
}

func (s *sectionSplit) done() (string, []string) {
	s.close()
	return s.before.String(), s.sections
}

// Binary reports whether a file section names a change without its content.
func Binary(section string) bool { return strings.Contains(section, "\nBinary files ") }

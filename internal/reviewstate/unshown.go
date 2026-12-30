package reviewstate

import (
	"cmp"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/hunks"
)

// UnshownIn lists the files that a diff says are changed without showing their
// content: binary files and git-lfs pointers.
func UnshownIn(diff string) []string {
	var out []string
	_, sections := hunks.Sections(diff)
	for _, section := range sections {
		if hidesContent(section) {
			names := hunks.SectionNames(section)
			out = append(out, cmp.Or(names.New, names.Old))
		}
	}
	slices.Sort(out)
	return out
}

// hidesContent looks at the first line that the new file has in the section.
func hidesContent(section string) bool {
	inHunk := false
	for line := range strings.Lines(section) {
		switch {
		case strings.HasPrefix(line, "@@ "):
			inHunk = true
		case !inHunk && (strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch")):
			return true
		case inHunk && (line[0] == '+' || line[0] == ' '):
			return strings.HasPrefix(line[1:], lfsPointer)
		}
	}
	return false
}

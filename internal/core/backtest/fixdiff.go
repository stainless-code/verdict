package backtest

import (
	"regexp"
	"strconv"
	"strings"
)

type diffLine struct {
	Path string
	Text string
	Line int
}

type fixDiff struct {
	Deleted []diffLine
	Added   []string
	Binary  bool
}

var hunkHeaderRe = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@`)

//nolint:revive,cyclop // one branch per unified-diff line shape reads truer than a state machine
func parseFixHunks(diff string) fixDiff {
	var out fixDiff
	oldPath, oldLine := "", 0
	last := map[string]int{}
	inHunk := false
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			oldPath, inHunk = "", false
		case !inHunk && strings.HasPrefix(line, "--- "):
			oldPath = diffPath(strings.TrimPrefix(line, "--- "), "a/")
		case !inHunk && strings.HasPrefix(line, "+++ "):
		case strings.HasPrefix(line, "Binary files "), line == "GIT binary patch":
			out.Binary = true
			inHunk = false
		case strings.HasPrefix(line, "@@ "):
			start, ok := hunkStart(line)
			if !ok {
				inHunk = false
				continue
			}
			oldLine, inHunk = start, true
		case !inHunk:
		case strings.HasPrefix(line, "-"):
			if oldPath != "" && oldLine > 0 && oldLine > last[oldPath] {
				out.Deleted = append(out.Deleted, diffLine{Path: oldPath, Line: oldLine, Text: strings.TrimPrefix(line, "-")})
				last[oldPath] = oldLine
			}
			oldLine++
		case strings.HasPrefix(line, "+"):
			out.Added = append(out.Added, strings.TrimPrefix(line, "+"))
		case strings.HasPrefix(line, " "):
			oldLine++
		case strings.HasPrefix(line, `\`):
		default:
			inHunk = false
		}
	}
	return out
}

func hunkStart(line string) (int, bool) {
	match := hunkHeaderRe.FindStringSubmatch(line)
	if match == nil {
		return 0, false
	}
	start, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}
	return start, true
}

func diffPath(raw, prefix string) string {
	path := strings.TrimSpace(raw)
	if path == "/dev/null" {
		return ""
	}
	if unquoted, ok := unquoteGitPath(path); ok {
		path = unquoted
	}
	return strings.TrimPrefix(path, prefix)
}

func unquoteGitPath(path string) (string, bool) {
	if len(path) < 2 || path[0] != '"' || path[len(path)-1] != '"' {
		return path, false
	}
	if unquoted, err := strconv.Unquote(path); err == nil {
		return unquoted, true
	}
	return path[1 : len(path)-1], true
}

package democore

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

const codeBadTarget = "bad-target"

const githubHost = "github.com"

const publicURLShape = "https://github.com/<owner>/<repo>/pull/<n>"

const pullSegments = 4

const pullMarker = "pull"

const (
	pullOwner = iota
	pullRepo
	pullKind
	pullNumber
)

var pullSuffixes = []string{"files", "commits", "checks"}

// Target is one parsed public pull request.
type Target struct {
	URL   string
	Owner string
	Repo  string
	Pr    string
}

// Slug is the owner/repo pair every downstream verb takes positionally.
func (t Target) Slug() string { return t.Owner + "/" + t.Repo }

// ParseTarget parses `https://github.com/<owner>/<repo>/pull/<n>`, the demo's
// optional positional. Everything else is refused with the wanted shape named.
func ParseTarget(raw string) (Target, *core.RefusalError) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Target{}, badTarget("empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return Target{}, badTarget("not a URL")
	}
	if u.Scheme != "https" {
		return Target{}, badTarget("want an https:// URL")
	}
	if ref := hostRefusal(u); ref != nil {
		return Target{}, ref
	}
	if hasEncodedPath(u) {
		return Target{}, badTarget("no percent escapes in the path")
	}
	target, ok := parsePullPath(u.Path)
	if !ok {
		return Target{}, badTarget("want the path " + "/<owner>/<repo>/pull/<n>")
	}
	target.URL = trimmed
	return target, nil
}

func hostRefusal(u *url.URL) *core.RefusalError {
	if u.User != nil || u.Port() != "" {
		return badTarget("no userinfo or port in the host")
	}
	if !strings.EqualFold(u.Host, githubHost) {
		return badTarget("want " + githubHost + " (this demo reads public GitHub pull requests only)")
	}
	return nil
}

func parsePullPath(path string) (Target, bool) {
	segments := splitPath(path)
	if len(segments) == pullSegments+1 && isPullSuffix(segments[pullSegments]) {
		segments = segments[:pullSegments]
	}
	if len(segments) != pullSegments {
		return Target{}, false
	}
	owner, name := segments[pullOwner], segments[pullRepo]
	marker, number := segments[pullKind], segments[pullNumber]
	if !validRepoName(owner) || !validRepoName(name) || marker != pullMarker || !validPrNumber(number) {
		return Target{}, false
	}
	return Target{Owner: owner, Repo: name, Pr: number}, true
}

func hasEncodedPath(u *url.URL) bool {
	return strings.Contains(u.RawPath, "%") || strings.Contains(u.EscapedPath(), "%")
}

func validRepoName(s string) bool {
	if !segmentShaped(s) {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

func splitPath(path string) []string {
	var out []string
	for segment := range strings.SplitSeq(strings.Trim(path, "/"), "/") {
		if segment != "" {
			out = append(out, segment)
		}
	}
	return out
}

func isPullSuffix(segment string) bool {
	return slices.Contains(pullSuffixes, segment)
}

func validPrNumber(s string) bool {
	if s == "" || s[0] == '0' {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	_, err := strconv.ParseUint(s, decimalBase, numberBits)
	return err == nil
}

func segmentShaped(s string) bool {
	return s != "" && s != "." && s != ".." && s[0] != '-'
}

func badTarget(why string) *core.RefusalError {
	return &core.RefusalError{Code: codeBadTarget, Message: core.Msgf("demo takes a public GitHub pull request URL: "+
		"%s (want "+publicURLShape+")", why)}
}

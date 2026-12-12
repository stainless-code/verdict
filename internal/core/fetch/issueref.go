package fetchcore

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	slugSep                 = "/"
	githubIssueParts        = 4
	githubIssueSlugParts    = 2
	githubIssueNumberIndex  = 3
	githubIssueSegmentIndex = 2
	githubIssuesSegment     = "issues"
)

type issueRef struct {
	kind   string
	slug   string
	number int
}

func (r issueRef) label() string {
	switch r.kind {
	case issueKindGitHub:
		return fmt.Sprintf("%s#%d", r.slug, r.number)
	default:
		return fmt.Sprintf("#%d", r.number)
	}
}

func (r issueRef) dedupeKey() string {
	return strings.ToLower(r.slug) + "#" + strconv.Itoa(r.number)
}

func issueInvalid(format string, args ...any) *core.RefusalError {
	return &core.RefusalError{Code: "issue-invalid", Message: core.Msgf(format, args...)}
}

func parseIssueRefs(refs []string, provider, repo string) ([]issueRef, *core.RefusalError) {
	sorted := slices.Clone(refs)
	slices.Sort(sorted)
	var out []issueRef
	seen := make(map[string]bool, len(sorted))
	for _, raw := range slices.Compact(sorted) {
		ref, refErr := resolveIssueRef(raw, provider, repo)
		if refErr != nil {
			return nil, refErr
		}
		key := ref.dedupeKey()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ref)
	}
	return out, nil
}

func resolveIssueRef(raw, provider, repo string) (issueRef, *core.RefusalError) {
	ref, refErr := parseIssueRef(raw)
	if refErr != nil {
		return issueRef{}, refErr
	}
	switch {
	case ref.kind != issueKindBare:
		return ref, nil
	case provider != providerGitHub:
		return issueRef{}, issueInvalid(msgIssueBareProvider, raw)
	default:
		return issueRef{kind: issueKindGitHub, slug: repo, number: ref.number}, nil
	}
}

func parseIssueRef(raw string) (issueRef, *core.RefusalError) {
	if raw == "" || raw != strings.TrimSpace(raw) || strings.ContainsAny(raw, " \t\r\n") {
		return issueRef{}, issueInvalid(msgIssueWhitespace, raw)
	}
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "https://github.com/"):
		return parseGitHubIssueURL(raw)
	case strings.Contains(raw, "://"):
		return issueRef{}, issueInvalid(msgIssueUnrecognized, raw)
	}
	if slug, tail, ok := strings.Cut(raw, "#"); ok {
		return parseNumberedIssueRef(raw, slug, tail)
	}
	if number, ok := positiveNumber(raw); ok {
		return issueRef{kind: issueKindBare, number: number}, nil
	}
	return issueRef{}, issueInvalid(msgIssueUnrecognized, raw)
}

func parseNumberedIssueRef(raw, slug, tail string) (issueRef, *core.RefusalError) {
	number, ok := positiveNumber(tail)
	if !ok {
		return issueRef{}, issueInvalid(msgIssueNeedsNumber, raw)
	}
	if slug == "" {
		return issueRef{kind: issueKindBare, number: number}, nil
	}
	if !validSlug(slug) {
		return issueRef{}, issueInvalid(msgIssueUnrecognized, raw)
	}
	return issueRef{kind: issueKindGitHub, slug: slug, number: number}, nil
}

func parseGitHubIssueURL(raw string) (issueRef, *core.RefusalError) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return issueRef{}, issueInvalid(msgIssueUnrecognized, raw)
	}
	parts := strings.Split(strings.Trim(parsed.Path, slugSep), slugSep)
	if len(parts) != githubIssueParts || parts[githubIssueSegmentIndex] != githubIssuesSegment {
		return issueRef{}, issueInvalid(msgIssueUnrecognized, raw)
	}
	slug := strings.Join(parts[:githubIssueSlugParts], slugSep)
	if !validSlug(slug) {
		return issueRef{}, issueInvalid(msgIssueUnrecognized, raw)
	}
	number, ok := positiveNumber(parts[githubIssueNumberIndex])
	if !ok {
		return issueRef{}, issueInvalid(msgIssueNeedsNumber, raw)
	}
	return issueRef{kind: issueKindGitHub, slug: slug, number: number}, nil
}

func positiveNumber(s string) (int, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	number, err := strconv.Atoi(s)
	if err != nil || number <= 0 {
		return 0, false
	}
	return number, true
}

func validSlug(slug string) bool {
	owner, name, ok := strings.Cut(slug, slugSep)
	return ok && validSlugPart(owner) && validSlugPart(name)
}

func validSlugPart(part string) bool {
	if part == "" || part == "." || part == ".." {
		return false
	}
	for _, r := range part {
		if !slugRune(r) {
			return false
		}
	}
	return true
}

func slugRune(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case r == '-', r == '_', r == '.':
		return true
	default:
		return false
	}
}

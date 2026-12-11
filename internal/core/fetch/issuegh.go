package fetchcore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func issueSourceURL(slug string, number int, hostURL string) string {
	if hostURL != "" {
		return hostURL
	}
	return fmt.Sprintf("https://github.com/%s/issues/%d", slug, number)
}

func closingIssues(ctx context.Context, ctx2 *fetchRunCtx) (nodes []any, more bool, text string, err error) {
	owner, name := readcommon.SplitOwner(ctx2.repo)
	res, err := ctx2.runner.ghFetch(ctx, readcommon.ClosingIssuesArgv(owner, name, ctx2.pr)...)
	text = issueReasonText(res)
	if err != nil {
		return nil, false, text, err
	}
	nodes, more, derr := readcommon.ClosingIssuesPage(res.Stdout)
	if derr != nil {
		return nil, false, "", jq.NewErrf("closing issues: %w (%s)", errUnreadableLinkedPage, derr.Error())
	}
	return nodes, more, text, nil
}

func readGitHubIssue(ctx context.Context, s *session, ref issueRef) issueRead {
	res, err := s.ghFetch(ctx,
		ghCmdAPI, apiReposPrefix+ref.slug+"/issues/"+strconv.Itoa(ref.number))
	text := issueReasonText(res)
	if err == nil {
		if doc, ok := decodeGitHubIssue(res.Stdout, ref); ok {
			return issueRead{doc: doc}
		}
		err = errUnreadableIssue
	}
	return issueRead{warn: fmt.Sprintf(msgIssueUnavailable, issueReason(text, err), ref.label())}
}

var errUnreadableIssue = errors.New("unreadable issue payload")

var errUnreadableLinkedPage = errors.New("unreadable linked-issue page")

func decodeGitHubIssue(stdout string, ref issueRef) (issueDoc, bool) {
	payload, err := jq.DecodeObject([]byte(stdout))
	if err != nil || payload[keyTitle] == nil {
		return issueDoc{}, false
	}
	number := ref.number
	if n, ok := jq.IntOf(payload[keyNumber]); ok && n > 0 {
		number = n
	}
	return issueDoc{
		source: issueSourceURL(ref.slug, number, jq.StrOf(payload["html_url"])),
		label:  ref.label(),
		title:  jq.StrOf(payload[keyTitle]),
		body:   jq.StrOf(payload[keyBody]),
	}, true
}

type linkedCandidate struct {
	node map[string]any
	ref  issueRef
}

func (c *linkedCandidate) source() string {
	if c.node == nil {
		return issueSourceURL(c.ref.slug, c.ref.number, "")
	}
	return issueSourceURL(c.ref.slug, c.ref.number, jq.StrOf(c.node["url"]))
}

func (c *linkedCandidate) read(ctx context.Context, ctx2 *fetchRunCtx) issueRead {
	if c.node == nil {
		return readGitHubIssue(ctx, ctx2.runner, c.ref)
	}
	return issueRead{doc: issueDoc{
		source: c.source(),
		label:  c.ref.label(),
		title:  jq.StrOf(c.node[keyTitle]),
		body:   jq.StrOf(c.node[keyBody]),
	}}
}

func linkedCandidates(gate []readcommon.LinkedIssue, nodes []any, repo string) []linkedCandidate {
	byKey := make(map[string]linkedCandidate, len(nodes)+len(gate))
	addGraphQLCandidates(byKey, nodes, repo)
	addKeywordCandidates(byKey, gate, repo)
	out := make([]linkedCandidate, 0, len(byKey))
	for _, candidate := range byKey {
		out = append(out, candidate)
	}
	slices.SortFunc(out, func(a, b linkedCandidate) int {
		if a.ref.number != b.ref.number {
			return a.ref.number - b.ref.number
		}
		return strings.Compare(a.ref.slug, b.ref.slug)
	})
	return out
}

func addGraphQLCandidates(byKey map[string]linkedCandidate, nodes []any, repo string) {
	for _, node := range nodes {
		candidate, ok := nodeCandidate(node, repo)
		if !ok {
			continue
		}
		byKey[candidate.ref.dedupeKey()] = candidate
	}
}

func addKeywordCandidates(byKey map[string]linkedCandidate, gate []readcommon.LinkedIssue, repo string) {
	for _, ref := range gate {
		slug := ref.Slug
		if slug == "" {
			slug = repo
		}
		if !validSlug(slug) {
			continue
		}
		candidate := linkedCandidate{ref: issueRef{kind: issueKindGitHub, slug: slug, number: ref.Number}}
		key := candidate.ref.dedupeKey()
		if _, seen := byKey[key]; seen {
			continue
		}
		byKey[key] = candidate
	}
}

func nodeCandidate(node any, repo string) (linkedCandidate, bool) {
	fields, ok := jq.AsMap(node)
	if !ok {
		return linkedCandidate{}, false
	}
	number, ok := jq.IntOf(fields[keyNumber])
	if !ok || number <= 0 {
		return linkedCandidate{}, false
	}
	slug := repo
	if repository, ok := jq.AsMap(fields["repository"]); ok {
		if name := jq.StrOf(repository["nameWithOwner"]); validSlug(name) {
			slug = name
		}
	}
	return linkedCandidate{node: fields, ref: issueRef{kind: issueKindGitHub, slug: slug, number: number}}, true
}

func issueReasonText(res core.Result) string {
	return res.Stderr + "\n" + res.Stdout
}

func issueReason(text string, err error) string {
	if _, ok := errors.AsType[*core.MissingToolError](err); ok {
		return reasonMissingTool
	}
	if errors.Is(err, errUnreadableLinkedPage) {
		return reasonHostError
	}
	lowered := strings.ToLower(text)
	switch {
	case strings.Contains(lowered, "404"), strings.Contains(lowered, "not_found"),
		strings.Contains(lowered, "not found"):
		return reasonNotFound
	// Rate-limit indicators come first: a throttled call answers 403 (or 429)
	// with a body that also says "Forbidden", and reading it as unauthorized
	// would send the operator after a credential that is already fine.
	case strings.Contains(lowered, "429"), strings.Contains(lowered, "rate_limit"),
		strings.Contains(lowered, "rate limit"):
		return reasonRateLimited
	case strings.Contains(lowered, "401"), strings.Contains(lowered, "403"),
		strings.Contains(lowered, "unauthorized"), strings.Contains(lowered, "forbidden"):
		return reasonUnauthorized
	default:
		return reasonHostError
	}
}

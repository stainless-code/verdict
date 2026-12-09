package calibratecore

import (
	"context"
	"errors"
	"net/url"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/jq"
)

// toolGlab is the CLI every GitLab live read goes through.
const toolGlab = "glab"

const providerGitLab = "gitlab"

// gitlabAPIPath renders one MR-scoped REST path. The repo rides as a
// single URL-encoded segment, so the read needs no project-id lookup.
func gitlabAPIPath(repo, pr, suffix string) string {
	return "projects/" + url.PathEscape(repo) + "/merge_requests/" + pr + suffix
}

var errGitLabCompareShape = errors.New("gitlab compare read unreadable")

func gitlabLivePR(ctx context.Context, st *state) (map[string]any, *core.RefusalError) {
	stdout, _, ok := coreexec.Host(ctx, st.commander(), toolGlab, cmdAPI, gitlabAPIPath(st.req.Repo, st.req.Pr, ""))
	if !ok {
		return nil, st.withWarnings(&core.RefusalError{Code: codePRReadFailed, Message: "could not read live PR state"})
	}
	if m, ok := decodeGitLabLivePR(stdout); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// decodeGitLabLivePR folds one merge-request payload onto the join's
// canonical keys; false reads an empty live state like the GitHub path.
func decodeGitLabLivePR(stdout string) (map[string]any, bool) {
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return nil, false
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return nil, false
	}
	return gitlabLivePRMap(m), true
}

// gitlabLivePRMap folds a merge-request payload onto the join's canonical
// keys (headRefOid, state, mergedAt): the head prefers sha with the
// diff-refs fallback fetch uses, and the state folds to the GitHub
// vocabulary the report shares.
func gitlabLivePRMap(m map[string]any) map[string]any {
	out := map[string]any{
		"headRefOid": gitlabLiveHead(m),
		"state":      gitlabLiveState(m),
	}
	if s, ok := m["merged_at"].(string); ok && s != "" {
		out["mergedAt"] = s
	}
	return out
}

func gitlabLiveHead(m map[string]any) string {
	if sha, ok := m["sha"].(string); ok && sha != "" {
		return sha
	}
	if refs, ok := m["diff_refs"].(map[string]any); ok {
		if sha, ok := refs["head_sha"].(string); ok {
			return sha
		}
	}
	return ""
}

func gitlabLiveState(m map[string]any) string {
	switch m["state"] {
	case "opened":
		return "OPEN"
	case "merged":
		return "MERGED"
	case "closed", "locked":
		return "CLOSED"
	default:
		return "UNKNOWN"
	}
}

// gitlabLiveChanged reads the files changed between the reviewed head and
// the live head through the repository compare read. A failed read warns
// exactly like the GitHub compare path and leaves resolved-unfixed off.
func gitlabLiveChanged(ctx context.Context, st *state, head0, live string) []any {
	if head0 == live {
		return []any{}
	}
	stdout, _, ok := coreexec.Host(ctx, st.commander(), toolGlab, cmdAPI,
		"projects/"+url.PathEscape(st.req.Repo)+"/repository/compare?from="+head0+"&to="+live)
	if !ok {
		st.warn("compare unavailable (rewritten history?) — changed-file evidence off, resolved reads as resolved-unfixed")
		return []any{}
	}
	files, err := gitlabCompareFiles(stdout)
	if err != nil {
		st.warn("compare unavailable (rewritten history?) — resolved reads as resolved-unfixed")
		return []any{}
	}
	return files
}

func gitlabCompareFiles(stdout string) ([]any, error) {
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return nil, jq.Sealed("gitlab compare", err)
	}
	m, _ := jq.AsMap(doc)
	diffs, listed := m["diffs"].([]any)
	if !listed {
		return nil, jq.Sealed("gitlab compare", errGitLabCompareShape)
	}
	var out []any
	for _, e := range diffs {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if path := gitlabDiffPath(em); path != "" {
			out = append(out, path)
		}
	}
	return out, nil
}

func gitlabDiffPath(em map[string]any) string {
	if s, ok := em["new_path"].(string); ok && s != "" {
		return s
	}
	if s, ok := em["old_path"].(string); ok {
		return s
	}
	return ""
}

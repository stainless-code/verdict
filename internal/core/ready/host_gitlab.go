package readycore

import (
	"context"
	"net/url"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/jq"
)

const toolGlab = "glab"

const keyPipelineStatus = "status"

const providerGitLab = "gitlab"

func gitlabAPIPath(repo, pr, suffix string) string {
	return "projects/" + url.PathEscape(repo) + "/merge_requests/" + pr + suffix
}

func gitlabCommitPath(repo, sha string) string {
	return "projects/" + url.PathEscape(repo) + "/repository/commits/" + url.PathEscape(sha)
}

func gitlabLive(ctx context.Context, st *state, dir string) *core.RefusalError {
	stderr, ref := gitlabReadLive(ctx, st)
	writeErrFile(st, dir+"/.ready.err", stderr)
	if ref != nil {
		return ref
	}
	applyLive(st, dir)
	return nil
}

func gitlabReadLive(ctx context.Context, st *state) (string, *core.RefusalError) {
	stdout, stderr, ok := coreexec.Host(ctx, st.commander(), toolGlab, "api", gitlabAPIPath(st.repo, st.pr, ""))
	if !ok {
		return stderr, st.withWarnings(&core.RefusalError{
			Code:    waitReadCode,
			Message: core.Msgf("could not read live merge request state for %s"+hashSep+"%s: %s", st.repo, st.pr, firstLine(stderr)),
		})
	}
	doc, derr := jq.Decode([]byte(stdout))
	if derr != nil {
		st.live = map[string]any{}
	} else if m, ok := jq.AsMap(doc); ok {
		st.live = gitlabLiveMap(m)
	} else {
		st.live = map[string]any{}
	}
	return stderr, nil
}

func gitlabLiveMap(m map[string]any) map[string]any {
	out := map[string]any{
		keyIsDraft:    gitlabDraft(m),
		keyMergeable:  gitlabMergeable(m),
		keyMergeState: gitlabMergeState(m),
		keyBody:       gitlabStr(m, "description"),
		keyState:      gitlabState(m),
		keyHeadRefOid: gitlabHead(m),
	}
	if s := gitlabStr(m, "merged_at"); s != "" {
		out["mergedAt"] = s
	}
	if hp, ok := m["head_pipeline"]; ok && hp != nil {
		out["head_pipeline"] = hp
	}
	return out
}

func gitlabStr(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func gitlabDraft(m map[string]any) bool {
	draft, ok := m["draft"].(bool)
	return ok && draft
}

func gitlabMergeable(m map[string]any) string {
	if conflicts, ok := m["has_conflicts"].(bool); ok {
		if conflicts || strings.EqualFold(gitlabStr(m, "detailed_merge_status"), "conflict") {
			return mergeConflicting
		}
		return mergeMergeable
	}
	return mergeUnknown
}

func gitlabMergeState(m map[string]any) string {
	if s := gitlabStr(m, "detailed_merge_status"); s != "" {
		return strings.ToUpper(s)
	}
	return mergeUnknown
}

func gitlabState(m map[string]any) string {
	switch gitlabStr(m, "state") {
	case "opened":
		return stateOpen
	case untilMerged:
		return waitMerged
	case "locked":
		// A locked MR is mid-merge, not closed: it can still become merged, so
		// `pr-wait --until closed` must not fire and `ready` must not call it closed.
		return stateOpen
	case untilClosed:
		return stateClosed
	default:
		return mergeUnknown
	}
}

func gitlabHead(m map[string]any) string {
	if sha := gitlabStr(m, "sha"); sha != "" {
		return sha
	}
	if refs, ok := m["diff_refs"].(map[string]any); ok {
		return gitlabStr(refs, "head_sha")
	}
	return ""
}

func gitlabChecks(ctx context.Context, st *state) error {
	stdout, stderr, ok := coreexec.Host(ctx, st.commander(), toolGlab, "api",
		gitlabAPIPath(st.repo, st.pr, "/pipelines?per_page=100"), "--paginate")
	var list []map[string]any
	if ok {
		list, ok = checkRows(stdout)
	}
	failNames := []string{}
	for _, m := range list {
		failNames = countFailPipeline(st, m, failNames)
	}
	st.ciTotal = len(list)
	if name, failed := headPipelineFail(st); failed && st.ciTotal == 0 {
		st.ciFail, st.ciTotal, ok = 1, 1, true
		failNames = append(failNames, name)
	}
	appendCIFailing(st, failNames)
	if !ok {
		return unreadChecks(stderr)
	}
	return nil
}

func countFailPipeline(st *state, m map[string]any, failNames []string) []string {
	if !isFailingPipeline(jq.StrOf(m[keyPipelineStatus])) {
		return failNames
	}
	st.ciFail++
	return append(failNames, pipelineName(m))
}

func isFailingPipeline(status string) bool {
	return status == "failed" || status == codeCanceled
}

func pipelineName(m map[string]any) string {
	return "#" + jq.R(jq.Alt(m["id"], "?")) + " " + jq.StrOf(m[keyPipelineStatus])
}

func headPipelineFail(st *state) (string, bool) {
	v, ok := st.live["head_pipeline"]
	if !ok || v == nil {
		return "", false
	}
	m, ok := v.(map[string]any)
	if !ok {
		return "", false
	}
	if !isFailingPipeline(jq.StrOf(m[keyPipelineStatus])) {
		return "", false
	}
	return "head pipeline " + jq.StrOf(m[keyPipelineStatus]), true
}

func gitlabRootNote(m map[string]any) (map[string]any, bool) {
	for _, n := range jq.Elements(m["notes"]) {
		nm, ok := n.(map[string]any)
		if !ok {
			continue
		}
		if sys, ok := nm["system"].(bool); ok && sys {
			continue
		}
		return nm, true
	}
	return nil, false
}

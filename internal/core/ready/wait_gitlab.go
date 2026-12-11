package readycore

import (
	"context"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/jq"
)

const keyID = "id"

func (*WaitProbe) gitlab(ctx context.Context, req *core.ReadRequest, until string) (*WaitSnapshot, error) {
	st := &state{req: &Request{ReadRequest: *req}, repo: req.Repo, pr: req.Pr}
	if _, ref := gitlabReadLive(ctx, st); ref != nil {
		return nil, ref
	}
	snapshot := &WaitSnapshot{
		State: jq.StrOf(st.live["state"]), Head: jq.StrOf(st.live[keyHeadRefOid]),
		Reviews: "[]", Threads: "[]",
	}
	checks, ref := gitlabWaitChecks(ctx, st, snapshot.Head)
	if ref != nil {
		return nil, ref
	}
	snapshot.Checks = jq.Compact(checks)
	snapshot.ChecksKnown, snapshot.ChecksDone, snapshot.ChecksGreen = tallyChecks(checks, gitlabWaitPipeline)
	if until == untilReviewChanged {
		if snapshot.Reviews, snapshot.Threads, ref = gitlabWaitReviews(ctx, st); ref != nil {
			return nil, ref
		}
	}
	if !validWaitState(snapshot) {
		return nil, incompleteRead()
	}
	return snapshot, nil
}

func gitlabWaitChecks(ctx context.Context, st *state, head string) ([]map[string]any, *core.RefusalError) {
	pipeline, ok := st.live["head_pipeline"].(map[string]any)
	if !ok {
		return nil, nil
	}
	current, ref := gitlabPipelineCurrent(ctx, st, pipeline, head)
	if ref != nil || !current {
		return nil, ref
	}
	return []map[string]any{{keyID: pipeline[keyID], keyPipelineStatus: pipeline[keyPipelineStatus]}}, nil
}

func gitlabPipelineCurrent(ctx context.Context, st *state, pipeline map[string]any, head string) (bool, *core.RefusalError) {
	sha := jq.StrOf(pipeline["sha"])
	if sha == "" || sha == head {
		return true, nil
	}
	// A merged-results or merge-train pipeline (ref refs/merge-requests/<iid>/merge
	// or /train) runs on a synthetic merge commit whose sha is never the head, so
	// it is current only when the head is one of that commit's parents.
	if !gitlabMergeRef(jq.StrOf(pipeline["ref"]), st.pr) {
		return false, nil
	}
	return gitlabCommitHasParent(ctx, st, sha, head)
}

func gitlabCommitHasParent(ctx context.Context, st *state, sha, parent string) (bool, *core.RefusalError) {
	stdout, stderr, ok := coreexec.Host(ctx, st.commander(), toolGlab, "api", gitlabCommitPath(st.repo, sha))
	if !ok {
		return false, gitlabWaitRead(st, "merge commit "+sha, stderr)
	}
	doc, err := jq.Decode([]byte(stdout))
	commit, isMap := jq.AsMap(doc)
	if err != nil || !isMap {
		return false, waitReadFailed()
	}
	for _, p := range jq.Elements(commit["parent_ids"]) {
		if jq.StrOf(p) == parent {
			return true, nil
		}
	}
	return false, nil
}

func gitlabMergeRef(ref, iid string) bool {
	rest, ok := strings.CutPrefix(ref, "refs/merge-requests/"+iid+"/")
	return ok && (rest == "merge" || rest == "train")
}

func gitlabWaitRead(st *state, what, stderr string) *core.RefusalError {
	return &core.RefusalError{
		Code:    waitReadCode,
		Message: core.Msgf("could not read %s for %s"+hashSep+"%s: %s", what, st.repo, st.pr, firstLine(stderr)),
	}
}

func gitlabWaitPipeline(check map[string]any) (bool, bool, bool) {
	switch jq.StrOf(check[keyPipelineStatus]) {
	case "created", "waiting_for_resource", "preparing", "waiting_for_callback", "pending", "running",
		"scheduled", "manual", "canceling":
		return false, false, true
	case "success", "skipped":
		return true, true, true
	case "failed", codeCanceled:
		return true, false, true
	}
	return false, false, false
}

func gitlabWaitReviews(ctx context.Context, st *state) (reviews, threads string, ref *core.RefusalError) {
	approvals, ref := gitlabReadApprovals(ctx, st)
	if ref != nil {
		return "", "", ref
	}
	rows, ref := gitlabReadThreadRows(ctx, st)
	if ref != nil {
		return "", "", ref
	}
	return jq.Compact(approvals), jq.Compact(rows), nil
}

func gitlabReadThreadRows(ctx context.Context, st *state) ([]any, *core.RefusalError) {
	discussions, stderr, err := postcore.HostThreads(ctx, st.commander(), st.env(), providerGitLab, st.repo, st.pr)
	if err != nil {
		return nil, gitlabWaitRead(st, "review threads", stderr)
	}
	rows := make([]map[string]any, 0, len(discussions))
	for i := range discussions {
		m, ok := discussions[i].Raw.(map[string]any)
		if !ok {
			return nil, waitReadFailed()
		}
		rows = append(rows, gitlabThreadRow(m))
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return strings.Compare(jq.R(a[keyID]), jq.R(b[keyID])) })
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	return out, nil
}

func gitlabThreadRow(m map[string]any) map[string]any {
	row := map[string]any{keyID: m[keyID], keyNotes: len(jq.Elements(m[keyNotes]))}
	if root, ok := gitlabRootNote(m); ok {
		row["resolved"] = root["resolved"]
	}
	return row
}

func gitlabReadApprovals(ctx context.Context, st *state) ([]string, *core.RefusalError) {
	stdout, stderr, ok := coreexec.Host(ctx, st.commander(), toolGlab, "api", gitlabAPIPath(st.repo, st.pr, "/approvals"))
	if !ok {
		return nil, gitlabWaitRead(st, "merge request approvals", stderr)
	}
	doc, err := jq.Decode([]byte(stdout))
	m, _ := jq.AsMap(doc)
	approved, listed := m["approved_by"].([]any)
	if err != nil || !listed {
		return nil, waitReadFailed()
	}
	names := []string{}
	for _, entry := range approved {
		if name, ok := approverName(entry); ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func approverName(entry any) (string, bool) {
	em, ok := entry.(map[string]any)
	if !ok {
		return "", false
	}
	user, ok := em["user"].(map[string]any)
	if !ok {
		return "", false
	}
	return jq.StrOf(user["username"]), true
}

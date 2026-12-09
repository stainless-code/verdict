package readycore

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/jq"
)

// azure reads one Azure observation through the same reads `ready` uses: the
// live pull request (state, head), its policies and statuses, and, for
// review-changed only, the reviewers and the comment threads. It writes no
// local file. The merge verdict is not read into the snapshot: nothing waits
// on it.
func (*WaitProbe) azure(ctx context.Context, req *core.ReadRequest, until string) (*WaitSnapshot, error) {
	st := &state{req: &Request{ReadRequest: *req}, repo: req.Repo, pr: req.Pr}
	read, _, ref := azureReadPull(ctx, st)
	if ref != nil {
		return nil, ref
	}
	snapshot := &WaitSnapshot{State: read.doc.State, Head: read.head, Reviews: "[]", Threads: "[]", Checks: "[]"}
	if err := azureWaitFillChecks(ctx, st, snapshot, until); err != nil {
		return nil, err
	}
	if until == untilReviewChanged {
		if snapshot.Reviews, snapshot.Threads, ref = azureWaitReviews(ctx, st, read.pr); ref != nil {
			return nil, ref
		}
	}
	if !validWaitState(snapshot) {
		return nil, incompleteRead()
	}
	return snapshot, nil
}

// azureWaitFillChecks tallies the head's checks into the snapshot. A read that
// failed refuses only when the wait is for the checks; any other wait carries
// the checks as unknown. Checks that cannot be tied to the head are unknown
// too, and never an empty list that reads as no checks.
func azureWaitFillChecks(ctx context.Context, st *state, snapshot *WaitSnapshot, until string) error {
	checks, unknown, err := azureHeadChecks(ctx, st)
	if err != nil {
		if until == untilChecksGreen || until == untilChecksDone {
			return azureReadRefusal(st, "checks: "+err.Error())
		}
		return nil
	}
	if unknown != "" {
		return nil
	}
	rows := make([]map[string]any, 0, len(checks))
	for _, check := range checks {
		rows = append(rows, map[string]any{keyID: check.Name, keyStatusState: check.State})
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return cmp.Compare(jq.R(a[keyID]), jq.R(b[keyID])) })
	snapshot.Checks = jq.Compact(rows)
	snapshot.ChecksKnown, snapshot.ChecksDone, snapshot.ChecksGreen = tallyChecks(rows, azureWaitCheck)
	return nil
}

// azureWaitCheck classifies one check as terminal, passed, known. A state
// outside the shared vocabulary stays unknown, so a new one can never read as
// finished.
func azureWaitCheck(check map[string]any) (bool, bool, bool) {
	switch jq.StrOf(check[keyStatusState]) {
	case azure.CheckPass:
		return true, true, true
	case azure.CheckFail:
		return true, false, true
	case azure.CheckPending:
		return false, false, true
	}
	return false, false, false
}

// azureWaitReviews renders the review signal as canonical JSON: every
// reviewer's vote, and each thread's resolution and comment count. A new vote,
// comment, reply, or resolution is what moves it. Both lists are sorted,
// because the API's order is not part of its contract.
func azureWaitReviews(ctx context.Context, st *state, pr *postcore.AzurePR) (reviews, threads string, ref *core.RefusalError) {
	voters, err := pr.Reviewers(ctx)
	if err != nil {
		return "", "", azureReadRefusal(st, "reviewers: "+err.Error())
	}
	live, stderr, err := postcore.HostThreads(ctx, st.commander(), st.env(), providerAzure, st.repo, st.pr)
	if err != nil {
		return "", "", azureReadRefusal(st, "review threads: "+cmpFirst(stderr, err.Error()))
	}
	rows := make([]map[string]any, 0, len(live))
	for i := range live {
		raw, ok := live[i].Raw.(map[string]any)
		if !ok || live[i].Unreadable {
			return "", "", waitReadFailed()
		}
		rows = append(rows, map[string]any{
			keyID: azure.ThreadID(raw), keyNotes: azure.CommentCount(raw), keyResolved: live[i].Resolved,
			keyDeleted: azure.DeletedCount(raw),
		})
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return cmp.Compare(jq.R(a[keyID]), jq.R(b[keyID])) })
	return jq.Compact(azureVoteRows(voters)), jq.Compact(rows), nil
}

func azureVoteRows(voters []azure.Reviewer) []map[string]any {
	out := make([]map[string]any, 0, len(voters))
	for _, voter := range voters {
		out = append(out, map[string]any{keyID: voter.ID, "vote": strconv.Itoa(voter.Vote)})
	}
	return out
}

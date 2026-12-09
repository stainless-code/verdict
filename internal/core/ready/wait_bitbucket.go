package readycore

import (
	"context"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/jq"
)

// bitbucket reads one Bitbucket observation through the same reads `ready`
// uses: the live pull request (state, head, participants), its commit
// statuses, and, for review-changed only, the comment threads. It writes no
// local file. The merge checks are not read: nothing waits on them.
func (*WaitProbe) bitbucket(ctx context.Context, req *core.ReadRequest, until string) (*WaitSnapshot, error) {
	st := &state{req: &Request{ReadRequest: *req}, repo: req.Repo, pr: req.Pr}
	bb, pull, _, ref := bitbucketReadPull(ctx, st)
	if ref != nil {
		return nil, ref
	}
	if pull.Head == "" {
		return nil, incompleteRead()
	}
	snapshot := &WaitSnapshot{State: jq.StrOf(st.live["state"]), Head: pull.Head, Reviews: "[]", Threads: "[]", Checks: "[]"}
	if err := bitbucketWaitFillChecks(ctx, st, bb, &pull, snapshot, until); err != nil {
		return nil, err
	}
	if until == untilReviewChanged {
		if snapshot.Reviews, snapshot.Threads, ref = bitbucketWaitReviews(ctx, st, pull.Doc); ref != nil {
			return nil, ref
		}
	}
	if !validWaitState(snapshot) {
		return nil, incompleteRead()
	}
	return snapshot, nil
}

// bitbucketWaitFillChecks tallies the head's statuses into the snapshot. A
// read that failed refuses only when the wait is for the checks; any other wait
// carries the checks as unknown.
func bitbucketWaitFillChecks(
	ctx context.Context, st *state, bb *postcore.BitbucketPR, pull *postcore.BitbucketPull, snapshot *WaitSnapshot, until string,
) error {
	rows, err := bitbucketStatusesOf(ctx, bb, pull)
	if err != nil {
		if until == untilChecksGreen || until == untilChecksDone {
			return bitbucketReadRefusal(st, "commit statuses: "+err.Error())
		}
		return nil
	}
	checks := bitbucketWaitChecks(rows)
	snapshot.Checks = jq.Compact(checks)
	snapshot.ChecksKnown, snapshot.ChecksDone, snapshot.ChecksGreen = tallyChecks(checks, bitbucketWaitStatus)
	return nil
}

// bitbucketWaitChecks reduces each status to the two facts a wait reads, so a
// timestamp the host refreshes cannot read as a change.
func bitbucketWaitChecks(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{keyStatusKey: row[keyStatusKey], keyStatusState: row[keyStatusState]})
	}
	return out
}

// bitbucketWaitStatus classifies one commit status as terminal, passed, known.
// The list is Bitbucket's whole state vocabulary; a state outside it stays
// unknown, so a new one can never read as finished.
func bitbucketWaitStatus(check map[string]any) (bool, bool, bool) {
	switch jq.StrOf(check[keyStatusState]) {
	case "INPROGRESS":
		return false, false, true
	case "SUCCESSFUL":
		return true, true, true
	case bitbucketStateFailed, bitbucketStateStopped:
		return true, false, true
	}
	return false, false, false
}

// bitbucketWaitReviews renders the review signal as canonical JSON: each
// participant's approval, and each thread's resolution and comment count. A new
// approval, change request, comment, reply, or resolution is what moves it.
// Both lists are sorted, because the API's order is not part of its contract.
func bitbucketWaitReviews(ctx context.Context, st *state, doc map[string]any) (reviews, threads string, ref *core.RefusalError) {
	participants, ok := bitbucketParticipants(doc)
	if !ok {
		return "", "", waitReadFailed()
	}
	live, stderr, err := postcore.HostThreads(ctx, st.commander(), st.env(), providerBitbucket, st.repo, st.pr)
	if err != nil {
		return "", "", bitbucketReadRefusal(st, "review threads: "+cmpFirst(stderr, err.Error()))
	}
	rows := make([]map[string]any, 0, len(live))
	for i := range live {
		root, ok := live[i].Raw.(map[string]any)
		if !ok {
			return "", "", waitReadFailed()
		}
		resolved, unreadable := bitbucket.Resolution(root)
		if unreadable {
			return "", "", waitReadFailed()
		}
		rows = append(rows, map[string]any{keyID: bitbucket.CommentID(root), keyNotes: live[i].Notes, keyResolved: resolved})
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return strings.Compare(jq.R(a[keyID]), jq.R(b[keyID])) })
	return jq.Compact(participants), jq.Compact(rows), nil
}

// bitbucketParticipants reads who took part: the account, whether it approved,
// and its review state. A participant the host did not describe is no list.
func bitbucketParticipants(doc map[string]any) ([]map[string]any, bool) {
	list, ok := doc["participants"].([]any)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		row, ok := bitbucketParticipant(entry)
		if !ok {
			return nil, false
		}
		out = append(out, row)
	}
	slices.SortStableFunc(out, func(a, b map[string]any) int { return strings.Compare(jq.R(a[keyUser]), jq.R(b[keyUser])) })
	return out, true
}

// bitbucketParticipant reads one participant, or reports that the host left
// out a fact a review signal needs.
func bitbucketParticipant(entry any) (map[string]any, bool) {
	participant, ok := jq.AsMap(entry)
	if !ok {
		return nil, false
	}
	user, _ := jq.AsMap(participant[keyUser])
	uuid, named := user["uuid"].(string)
	approved, flagged := participant["approved"].(bool)
	review := participant["state"]
	if _, text := review.(string); !named || uuid == "" || !flagged || (review != nil && !text) {
		return nil, false
	}
	return map[string]any{keyUser: uuid, "approved": approved, keyStatusState: review}, true
}

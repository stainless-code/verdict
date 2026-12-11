package readycore

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/jq"
)

func (*WaitProbe) forgejo(ctx context.Context, req *core.ReadRequest, until string) (*WaitSnapshot, error) {
	st := &state{req: &Request{ReadRequest: *req}, repo: req.Repo, pr: req.Pr}
	pr, doc, _, ref := forgejoReadPull(ctx, st)
	if ref != nil {
		return nil, ref
	}
	snapshot := &WaitSnapshot{State: doc.State, Head: doc.Head, Reviews: "[]", Threads: "[]", Checks: "[]"}
	if err := forgejoWaitFillChecks(ctx, st, pr, snapshot, until); err != nil {
		return nil, err
	}
	if until == untilReviewChanged {
		if snapshot.Reviews, snapshot.Threads, ref = forgejoWaitReviews(ctx, st, pr); ref != nil {
			return nil, ref
		}
	}
	if !validWaitState(snapshot) {
		return nil, incompleteRead()
	}
	return snapshot, nil
}

func forgejoWaitFillChecks(
	ctx context.Context, st *state, pr *postcore.ForgejoPR, snapshot *WaitSnapshot, until string,
) error {
	rows, err := pr.Statuses(ctx, snapshot.Head)
	if err != nil {
		if until == untilChecksGreen || until == untilChecksDone {
			return forgejoReadRefusal(st, "commit statuses: "+err.Error())
		}
		return nil
	}
	checks := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		checks = append(checks, forgejoStatusRow(row))
	}
	slices.SortStableFunc(checks, func(a, b map[string]any) int { return cmp.Compare(jq.R(a["context"]), jq.R(b["context"])) })
	snapshot.Checks = jq.Compact(checks)
	snapshot.ChecksKnown, snapshot.ChecksDone, snapshot.ChecksGreen = tallyChecks(checks, forgejoWaitStatus)
	return nil
}

func forgejoWaitStatus(check map[string]any) (bool, bool, bool) {
	return forgejo.CheckVerdict(jq.StrOf(check[keyStatusState]))
}

func forgejoWaitReviews(ctx context.Context, st *state, pr *postcore.ForgejoPR) (reviews, threads string, ref *core.RefusalError) {
	list, err := pr.Reviews(ctx)
	if err != nil {
		return "", "", forgejoReadRefusal(st, "reviews: "+err.Error())
	}
	live, stderr, err := postcore.HostThreads(ctx, st.commander(), st.env(), providerForgejo, st.repo, st.pr)
	if err != nil {
		return "", "", forgejoReadRefusal(st, "review threads: "+cmpFirst(stderr, err.Error()))
	}
	rows := make([]map[string]any, 0, len(live))
	for i := range live {
		conversation, ok := live[i].Raw.([]map[string]any)
		if !ok || len(conversation) == 0 || live[i].Unreadable {
			return "", "", waitReadFailed()
		}
		rows = append(rows, map[string]any{
			keyID: jq.Interp(conversation[0][keyID]), keyNotes: live[i].Notes, keyResolved: live[i].Resolved,
		})
	}
	slices.SortStableFunc(rows, func(a, b map[string]any) int { return cmp.Compare(jq.R(a[keyID]), jq.R(b[keyID])) })
	return jq.Compact(forgejoReviewRows(list)), jq.Compact(rows), nil
}

func forgejoReviewRows(list []forgejo.Review) []map[string]any {
	kept := make([]forgejo.Review, 0, len(list))
	for i := range list {
		if list[i].State != forgejo.StatePending {
			kept = append(kept, list[i])
		}
	}
	slices.SortStableFunc(kept, func(a, b forgejo.Review) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.State, b.State), cmp.Compare(a.SubmittedAt, b.SubmittedAt))
	})
	out := make([]map[string]any, 0, len(kept))
	for i := range kept {
		out = append(out, map[string]any{
			keyID: strconv.Itoa(kept[i].ID), keyStatusState: kept[i].State, "submitted_at": kept[i].SubmittedAt,
			"stale": kept[i].Stale, "dismissed": kept[i].Dismissed,
		})
	}
	return out
}

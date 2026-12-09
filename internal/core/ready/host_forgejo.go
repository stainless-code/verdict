package readycore

import (
	"context"

	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/forgejo"
)

const providerForgejo = "forgejo"

// forgejoLive reads the live pull request and folds it onto the canonical keys
// the shared tail applies.
func forgejoLive(ctx context.Context, st *state, dir string) *core.RefusalError {
	_, doc, stderr, ref := forgejoReadPull(ctx, st)
	writeErrFile(st, dir+"/.ready.err", stderr)
	if ref != nil {
		return ref
	}
	forgejoMergeability(st, &doc)
	applyLive(st, dir)
	return nil
}

// forgejoReadPull is the pull request read alone, with no bundle directory:
// `pr-wait` shares it and must write no local file. It returns the host's
// stderr for the caller that stages it.
func forgejoReadPull(ctx context.Context, st *state) (*postcore.ForgejoPR, forgejo.PullDoc, string, *core.RefusalError) {
	pr, ref := postcore.OpenForgejo(st.commander(), st.env(), st.repo, st.pr)
	if ref != nil {
		return nil, forgejo.PullDoc{}, "", st.withWarnings(ref)
	}
	doc, stderr, err := pr.Pull(ctx)
	if err != nil {
		return nil, doc, stderr, forgejoReadRefusal(st, cmpFirst(stderr, err.Error()))
	}
	st.live = map[string]any{
		keyIsDraft: doc.Draft, keyState: doc.State, keyBody: doc.Body, keyHeadRefOid: doc.Head,
		keyMergeable: mergeUnknown, keyMergeState: mergeUnknown,
	}
	return pr, doc, stderr, nil
}

func forgejoReadRefusal(st *state, why string) *core.RefusalError {
	return st.withWarnings(&core.RefusalError{
		Code:    waitReadCode,
		Message: core.Msgf("could not read live pull request state for %s"+hashSep+"%s: %s", st.repo, st.pr, firstLine(why)),
	})
}

// forgejoMergeability settles the two merge fields from the one flag the host
// gives. `true` is mergeable. `false` is not a conflict: the host answers it
// for a conflict, a conflict check still running, a check that errored, and a
// work-in-progress pull request alike. So it reads as unknown, and on an open
// pull request that is not a draft it blocks as a signal nobody could read
// rather than letting a conflicted pull request read as ready.
func forgejoMergeability(st *state, doc *forgejo.PullDoc) {
	if doc.Mergeable != nil && *doc.Mergeable {
		st.live[keyMergeable], st.live[keyMergeState] = mergeMergeable, mergeClean
		return
	}
	if doc.State != stateOpen || doc.Draft {
		return
	}
	why := "the host did not say whether it merges"
	if doc.Mergeable != nil {
		why = "the host answers not mergeable for a conflict, a conflict check still running, or a failed check alike"
	}
	st.blockers = append(st.blockers, Blocker{
		Kind:   kindSignalUnknown,
		Detail: "could not establish git mergeability: " + why,
		Action: "re-run ready; if it persists, check the pull request for a conflict on the host",
	})
}

// forgejoChecks tallies the head's commit statuses. A read that did not answer,
// or a state the host does not define, is an error: it must never count as a
// head with no checks or as a pass.
func forgejoChecks(ctx context.Context, st *state) error {
	rows, err := forgejoHeadStatuses(ctx, st)
	if err != nil {
		return err
	}
	// The tally is published only once every status has validated, so a read
	// that errors part-way never leaves a failing count beside a zero total.
	failNames := []string{}
	for _, row := range rows {
		if _, _, known := forgejo.CheckVerdict(row.State); !known {
			return unreadChecks("a status carries no state the host defines")
		}
		if forgejo.Failing(row.State) {
			failNames = append(failNames, row.Context)
		}
	}
	st.ciFail, st.ciTotal = len(failNames), len(rows)
	appendCIFailing(st, failNames)
	return nil
}

func forgejoHeadStatuses(ctx context.Context, st *state) ([]forgejo.Status, error) {
	pr, ref := postcore.OpenForgejo(st.commander(), st.env(), st.repo, st.pr)
	if ref != nil {
		return nil, unreadChecks(ref.Message)
	}
	rows, err := pr.Statuses(ctx, liveString(st.live, keyHeadRefOid))
	if err != nil {
		return nil, unreadChecks(err.Error())
	}
	return rows, nil
}

// forgejoStatusRow is the two facts a wait reads of one status.
func forgejoStatusRow(row forgejo.Status) map[string]any {
	return map[string]any{"context": row.Context, keyStatusState: row.State}
}

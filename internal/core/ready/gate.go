package readycore

import (
	"context"
	"slices"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/core/risk"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	reviewAgain = "review the change again, then re-run ready"
	statusFail  = "fail"
)

// askTheGate blocks on every no of a review that covers exactly this head, so
// ready never says yes where gate says no. Without such a review there is
// nothing to ask: the change still has to be reviewed. A review nobody can read
// is a no as well.
func (st *state) askTheGate(ctx context.Context, dir string) {
	reviews := readcommon.ReadStoredReceipts(dir, risk.CoverageIdentity(dir, readcommon.PrField(dir, readyHeadSHA)))
	if reviews.Current == nil && reviews.Broken == "" {
		return
	}
	read := st.req.ReadRequest
	quiet := core.Runtime{}
	if read.Runtime != nil {
		quiet = *read.Runtime
	}
	quiet.Progress = nil
	read.Runtime = &quiet
	resp, ref := reportcore.Run(ctx, &reportcore.Request{ReadRequest: read, Flags: reportcore.Flags{
		Check: approval.DefaultApprovalTier, Coverage: "require", Live: "skip",
	}})
	if ref != nil {
		st.unreadableReview(ref)
		return
	}
	if !resp.GateFailed {
		return
	}
	st.gateFindings = resp.WhatIsWrong()
	if resp.Gate.EvidenceIsSpec {
		st.blockers = slices.DeleteFunc(st.blockers, reviewOwed)
	}
	st.blockOnUnfinished(resp.Gate)
	for i := range resp.Gate.Dimensions {
		st.blockOn(resp.Gate, &resp.Gate.Dimensions[i])
	}
}

func (st *state) blockOnUnfinished(gate *core.ReportGate) {
	action := reviewAgain
	switch {
	case gate.Unfinished == "":
		return
	case gate.Running:
		action = "wait until the review that is running has ended, or, if it was killed, " + reviewAgain
	}
	st.blockers = append(st.blockers, Blocker{
		Kind: kindReviewInsufficient, Detail: "the reviewer did not finish: " + gate.Unfinished, Action: action,
	})
}

func (st *state) blockOn(gate *core.ReportGate, dim *core.GateDimension) {
	if (dim.Status != statusFail && dim.Status != "unknown") || dim.ID == "evidence" && gate.EvidenceIsSpec {
		return
	}
	blocker, ok := gateBlocker(gate, dim)
	if !ok || reviewOwed(blocker) && slices.ContainsFunc(st.blockers, reviewOwed) {
		return
	}
	st.blockers = append(st.blockers, blocker)
}

// unreadableReview blocks on a stored review whose findings gate cannot read. A
// new review brings a missing store back, and no review a broken one.
func (st *state) unreadableReview(ref *core.RefusalError) {
	switch {
	case ref.Code == readcommon.CodeMissingFindings:
		st.blockers = append(st.blockers, Blocker{
			Kind: kindReviewInsufficient, Detail: "the stored review cannot be read: " + ref.Message, Action: reviewAgain,
		})
	case st.storeProblem == "":
		st.blockers = append(st.blockers, unknownComplianceBlocker(ref.Message))
	}
}

// gateBlocker says who clears a no of the gate: the author, by changing the
// code, or only another review. Compliance has blockers of its own.
func gateBlocker(gate *core.ReportGate, dim *core.GateDimension) (Blocker, bool) {
	unfinished := gate.Resume || gate.Restart != "" || gate.Blocked != ""
	switch {
	case dim.ID == "findings" && dim.Status == statusFail:
		return Blocker{Kind: kindFindingsOpen, Detail: dim.Detail, Action: "fix the open findings or dismiss them, then re-run ready"}, true
	case dim.ID == "spec" && gate.Try["spec"] == "" && !unfinished:
		return Blocker{Kind: kindSpecNotMet, Detail: dim.Detail, Action: specAction(dim)}, true
	case slices.Contains([]string{"findings", "spec", "evidence", "coverage"}, dim.ID):
		return Blocker{Kind: kindReviewInsufficient, Detail: dim.Detail, Action: reviewAction(gate, dim)}, true
	}
	return Blocker{}, false
}

func specAction(dim *core.GateDimension) string {
	if dim.Status == statusFail {
		return panelcore.SpecFix
	}
	return panelcore.SpecSplit
}

func reviewAction(gate *core.ReportGate, dim *core.GateDimension) string {
	if try := gate.Try[dim.ID]; try != "" {
		return try + ", then re-run ready"
	}
	return reviewAgain
}

func reviewOwed(b Blocker) bool { return b.Kind == kindReviewInsufficient }

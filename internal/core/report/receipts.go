package reportcore

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const specUnreadStatus = "unread"

// Every reason to know nothing about the points of the issue is a no: a review
// without them is never "all met".
const (
	specOldReason      = "the stored review does not hold the points of the issue, an older verdict wrote it"
	specUngradedReason = "no reviewer graded the points of the issue"
	specBrokenReason   = "the stored review holds points of the issue that cannot be read"
)

// loadStateSpec reads what the reviewers said about every point of the issue
// from the one review the gate judges.
func loadStateSpec(st *state) {
	checks, why := storedSpecChecks(st)
	st.specPoints = specPointsOf(st, checks)
	if st.reviews.Current != nil && (why == "" || why == specUngradedReason) {
		st.specPoints = append(st.specPoints, ungradedPoints(st, checks)...)
	}
	st.specFailures = append(st.specFailures, failedChecks(checks)...)
	if at := slices.IndexFunc(st.specPoints, func(p specPoint) bool { return p.standing == pointUnread }); at >= 0 {
		st.specFailures = append(st.specFailures, core.SpecFailure{
			Status: specUnreadStatus, Item: openPointDetail([]*specPoint{&st.specPoints[at]}),
		})
	}
	if why != "" {
		st.specUnread = why
		st.specFailures = append(st.specFailures, core.SpecFailure{Status: specUnreadStatus, Item: why})
	}
}

func failedChecks(checks []core.SpecCheck) []core.SpecFailure {
	var out []core.SpecFailure
	for i := range checks {
		if status := checks[i].Status; status == specViolated || status == specUnmet {
			out = append(out, core.SpecFailure{Status: status, Item: checks[i].Item})
		}
	}
	return out
}

// storedSpecChecks returns the rows it can read, and why they are not all of
// them. An issue without points has no rows and no reason.
func storedSpecChecks(st *state) (checks []core.SpecCheck, why string) {
	if broken := st.reviews.Broken; broken != "" {
		return nil, broken + " cannot be read, so nobody knows how the points of the issue stand"
	}
	judged := st.reviews.Judged()
	if judged == nil {
		return nil, ""
	}
	stored, written := judged.Doc["spec_checks"]
	rows, isList := stored.([]any)
	hasPoints := st.currentEvidenceReceipt() != nil && st.currentEvidenceReceipt().Spec.Total > 0
	switch {
	case written && !isList:
		return nil, specBrokenReason
	case len(rows) > 0 || !hasPoints:
		return decodeSpecRows(rows)
	case written:
		return nil, specUngradedReason
	}
	return nil, specOldReason
}

func decodeSpecRows(rows []any) (checks []core.SpecCheck, why string) {
	for _, row := range rows {
		raw, err := jq.Marshal(row)
		var check core.SpecCheck
		if err != nil || json.Unmarshal(raw, &check) != nil || strings.TrimSpace(check.Item) == "" {
			why = specBrokenReason
			continue
		}
		checks = append(checks, check)
	}
	return checks, why
}

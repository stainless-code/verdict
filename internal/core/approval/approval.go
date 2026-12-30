// Package approval derives one verdict-owned approval decision from stored
// findings. No model writes the result.
package approval

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// DefaultApprovalTier withholds approval from any open finding at important
// or above when no stricter policy or gate tier is configured.
const DefaultApprovalTier = "important"

const (
	quoteVerified  = "verified"
	quoteUnchecked = "unchecked"

	missingEvidence = "evidence receipt missing"

	droppedClauseReason = ": unverified finding named by block clause"

	specStatusUnmet = "unmet"
	// specStatusUnread is a receipt that does not hold the points; its item is
	// the whole reason.
	specStatusUnread = "unread"
)

// Evidence is the evidence input to one approval decision: the receipt that
// backs the reviewed head, or why the bundle carries none. A nil receipt is
// never sufficient — a decision without evidence is an insufficient decision,
// not a clean one.
type Evidence struct {
	Receipt *core.EvidenceReceipt
	// Missing names why no current receipt backs the head, without the
	// `review-insufficient` code. It is read only when Receipt is nil.
	Missing string
}

// EligibleFindings returns the stored findings whose quote standing is
// verified, preserving store order.
func EligibleFindings(entries []any) []any {
	out := make([]any, 0, len(entries))
	for _, entry := range entries {
		if Verified(entry) {
			out = append(out, entry)
		}
	}
	return out
}

// Verified reports whether one stored finding carries the verified quote
// standing the evidence pass stamps. A finding without the record, or with a
// standing this build does not know, is not verified.
func Verified(entry any) bool {
	if QuoteStatus(entry) != quoteVerified {
		return false
	}
	return CrossEligible(entry)
}

// CrossEligible reports whether one finding's cross standing lets it gate. A
// manual capture carries no stamp and keeps quote-only eligibility; a stamp the
// panel derived from a captured execution must be complete and confirmed.
func CrossEligible(entry any) bool {
	verification := readcommon.FieldOf(entry, "verification")
	cross := readcommon.FieldOf(verification, "cross")
	return cross == nil || (QuoteStatus(entry) == quoteVerified && panelcore.EligibleCross(cross))
}

// Evaluate derives approval from the visible, open findings, the configured
// block clauses, the spec checks that failed, and the deterministic evidence
// receipt. Gating requires a verified quote: an unverified finding never enters
// GatingSigs, and a gating finding without one makes the decision insufficient
// instead of clean. comp must be evaluated over the unfiltered stored findings
// so clauseSigs can see, and refuse, an unverified blocker.
func Evaluate(
	entries []any,
	tier, category string,
	comp *config.ReadCompliance,
	specFailures []core.SpecFailure,
	ev Evidence,
) *core.ApprovalReceipt {
	threshold := tier
	if threshold == "" {
		threshold = DefaultApprovalTier
	}
	limit := core.TierRank(threshold)
	// Both lists stay allocated: record.json publishes them as arrays, and a
	// nil slice renders as null, which the schema refuses.
	gating, unbacked := gatingSigs(entries, limit, category)
	clauses, droppedClause := clauseSigs(comp, entries, &gating, &unbacked)
	got := evaluateOutcome(&decision{
		threshold:     threshold,
		gating:        gating,
		unbacked:      unbacked,
		specFailures:  specFailures,
		droppedClause: droppedClause,
		ev:            ev,
	})
	return &core.ApprovalReceipt{
		Approved:     got.approved,
		Insufficient: got.insufficient,
		Reason:       got.reason,
		Tier:         threshold,
		GatingSigs:   gating,
		Clauses:      clauses,
	}
}

type decision struct {
	ev            Evidence
	threshold     string
	gating        []string
	unbacked      []string
	specFailures  []core.SpecFailure
	droppedClause bool
}

type outcome struct {
	reason       string
	approved     bool
	insufficient bool
}

func evaluateOutcome(in *decision) outcome {
	if got, settled := evidenceOutcome(in); settled {
		return got
	}
	if len(in.gating) > 0 {
		return outcome{reason: "open findings at-or-above " + in.threshold}
	}
	if reason := specFailureReason(in.specFailures); reason != "" {
		return outcome{reason: reason}
	}
	if in.droppedClause {
		return outcome{approved: false, insufficient: true, reason: core.CodeReviewInsufficient + droppedClauseReason}
	}
	if len(in.unbacked) > 0 {
		return outcome{
			approved:     false,
			insufficient: true,
			reason:       core.CodeReviewInsufficient + ": finding " + in.unbacked[0] + " has no verified quote",
		}
	}
	if !in.ev.Receipt.Receipts.Complete {
		return outcome{approved: false, insufficient: true, reason: incompleteReceiptsReason(in.ev.Receipt)}
	}
	return outcome{approved: true, reason: "no gating findings"}
}

func incompleteReceiptsReason(ev *core.EvidenceReceipt) string {
	if missing := ev.Receipts.Total - ev.Receipts.Covered; missing > 0 {
		return fmt.Sprintf("%s: receipts missing for %d of %d hunks",
			core.CodeReviewInsufficient, missing, ev.Receipts.Total)
	}
	return insufficientReason(ev)
}

func unreadPoints(failure core.SpecFailure) bool { return failure.Status == specStatusUnread }

func specFailureReason(failures []core.SpecFailure) string {
	first := func(match func(core.SpecFailure) bool) (string, bool) {
		at := slices.IndexFunc(failures, match)
		if at < 0 {
			return "", false
		}
		return failures[at].Item, true
	}
	if reason, unread := first(unreadPoints); unread {
		return reason
	}
	unmet, isUnmet := first(func(f core.SpecFailure) bool { return f.Status == specStatusUnmet })
	_, violated := first(func(f core.SpecFailure) bool { return f.Status != specStatusUnmet })
	switch {
	case violated && isUnmet:
		return "violated spec check; unmet spec check: " + unmet
	case violated:
		return "violated spec check"
	case isUnmet:
		return "unmet spec check: " + unmet
	}
	return ""
}

func evidenceOutcome(in *decision) (outcome, bool) {
	got, settled := receiptOutcome(in.ev)
	if !settled {
		return outcome{}, false
	}
	if len(in.gating) > 0 {
		got.reason = "open findings at-or-above " + in.threshold + "; " + got.reason
	}
	return got, true
}

func receiptOutcome(ev Evidence) (outcome, bool) {
	if ev.Receipt == nil {
		reason := ev.Missing
		if reason == "" {
			reason = missingEvidence
		}
		return outcome{approved: false, insufficient: true, reason: core.CodeReviewInsufficient + ": " + reason}, true
	}
	if ev.Receipt.Insufficient {
		return outcome{approved: false, insufficient: true, reason: insufficientReason(ev.Receipt)}, true
	}
	return outcome{}, false
}

func insufficientReason(ev *core.EvidenceReceipt) string {
	for _, gap := range ev.Gaps {
		if trimmed := strings.TrimSpace(gap); trimmed != "" {
			return core.CodeReviewInsufficient + ": " + trimmed
		}
	}
	return core.CodeReviewInsufficient + ": evidence checks insufficient"
}

func gatingSigs(entries []any, limit int, category string) (gating, unbacked []string) {
	gating, unbacked = []string{}, []string{}
	for _, item := range readcommon.VisibleFindings(entries) {
		obj, ok := item.(*jq.Obj)
		if !ok || !blocks(obj, limit, category) {
			continue
		}
		sig := jq.R(readcommon.FieldOf(obj, "sig"))
		if Verified(obj) {
			gating = append(gating, sig)
			continue
		}
		unbacked = appendUnique(unbacked, sig)
	}
	return gating, unbacked
}

func blocks(obj *jq.Obj, limit int, category string) bool {
	if readcommon.StatusOf(obj) != "open" {
		return false
	}
	if category != "" && core.CategoryOf(obj) != category {
		return false
	}
	severity, _ := obj.Get("severity")
	return core.GateRank(severity) <= limit
}

func clauseSigs(comp *config.ReadCompliance, entries []any, gating, unbacked *[]string) ([]string, bool) {
	if comp == nil {
		return []string{}, false
	}
	backed := verifiedSigs(entries)
	clauses := []string{}
	dropped := false
	for i := range comp.Blockers {
		blocker := &comp.Blockers[i]
		if !backed[blocker.Finding.Sig] {
			dropped = true
			*unbacked = appendUnique(*unbacked, blocker.Finding.Sig)
			continue
		}
		clauses = appendUnique(clauses, blocker.Clause)
		if sig := blocker.Finding.Sig; sig != "" {
			*gating = appendUnique(*gating, sig)
		}
	}
	return clauses, dropped
}

func verifiedSigs(entries []any) map[string]bool {
	out := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if !Verified(entry) {
			continue
		}
		if sig := jq.R(readcommon.FieldOf(entry, "sig")); sig != "" {
			out[sig] = true
		}
	}
	return out
}

func appendUnique(dst []string, val string) []string {
	if slices.Contains(dst, val) {
		return dst
	}
	return append(dst, val)
}

// UnbackedClauses retains insufficiency when compliance filters a candidate.
func UnbackedClauses(comp *config.ReadCompliance, entries []any) bool {
	backed := verifiedSigs(entries)
	for i := range comp.Blockers {
		if !backed[comp.Blockers[i].Finding.Sig] {
			return true
		}
	}
	return false
}

// Views adapts stored entries to the compliance evaluator's finding shape.
func Views(entries []any) []config.FindingView {
	out := make([]config.FindingView, 0, len(entries))
	for _, entry := range entries {
		obj, ok := entry.(*jq.Obj)
		if !ok {
			continue
		}
		out = append(out, config.FindingView{
			Sig:      jq.R(readcommon.FieldOf(obj, "sig")),
			Path:     jq.R(readcommon.FieldOf(obj, "path")),
			Category: jq.R(readcommon.FieldOf(obj, "category")),
			Severity: jq.R(readcommon.FieldOf(obj, "severity")),
			Status:   jq.R(readcommon.FieldOf(obj, "status")),
		})
	}
	return out
}

// QuoteStatus reads the evidence standing stored on one finding. A store
// without the field, or with a value this build does not know, reads
// unchecked: never verified.
func QuoteStatus(entry any) string {
	value := readcommon.FieldOf(entry, "verification")
	record, ok := value.(*jq.Obj)
	if !ok {
		return quoteUnchecked
	}
	quote, _ := record.Get("quote")
	if status, ok := quote.(string); ok && status != "" {
		return status
	}
	return quoteUnchecked
}

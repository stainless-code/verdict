package reportcore

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	"github.com/stainless-code/verdict/internal/core/risk"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type evidenceLoadKind int

const (
	evidenceMissing evidenceLoadKind = iota
	evidenceUnreadable
	evidenceStale
	evidencePresent
)

type evidenceState struct {
	receipt      *core.EvidenceReceipt
	recordedHead string
	kind         evidenceLoadKind
	recordExists bool
}

const (
	quoteStatusVerified   = "verified"
	quoteStatusUnverified = "unverified"
	evidenceWarnPrefix    = "evidence: "
)

func loadStateEvidence(st *state) {
	var stale, unreadable *evidenceState
	for _, suffix := range []string{readcommon.PostSuffix, readcommon.RecordSuffix} {
		state := storedEvidence(st, suffix)
		switch state.kind {
		case evidencePresent:
			st.evidence = state
			return
		case evidenceStale:
			if stale == nil {
				stale = state
			}
		case evidenceUnreadable:
			unreadable = state
		case evidenceMissing:
		}
	}
	switch {
	case stale != nil:
		st.evidence = stale
	case unreadable != nil:
		st.evidence = unreadable
	default:
		st.evidence = &evidenceState{kind: evidenceMissing, recordExists: st.recordExists()}
	}
}

func storedEvidence(st *state, suffix string) *evidenceState {
	raw, err := jq.CappedFile(st.dir+suffix, jq.MaxPRBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &evidenceState{kind: evidenceMissing}
		}
		return &evidenceState{kind: evidenceUnreadable, recordExists: true}
	}
	var doc struct {
		Evidence *core.EvidenceReceipt `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return &evidenceState{kind: evidenceUnreadable, recordExists: true}
	}
	if doc.Evidence == nil {
		return &evidenceState{kind: evidenceMissing, recordExists: true}
	}
	state := &evidenceState{receipt: doc.Evidence, recordedHead: doc.Evidence.Head, recordExists: true}
	if evidenceCurrent(st, doc.Evidence) {
		state.kind = evidencePresent
	} else {
		state.kind = evidenceStale
	}
	return state
}

func (st *state) recordExists() bool {
	for _, suffix := range []string{readcommon.PostSuffix, readcommon.RecordSuffix} {
		if _, err := os.Stat(st.dir + suffix); err == nil {
			return true
		}
	}
	return false
}

func evidenceCurrent(st *state, ev *core.EvidenceReceipt) bool {
	current := risk.CoverageIdentity(st.dir, st.headSHA)
	return current != "" && receiptIdentity(ev) == current
}

func receiptIdentity(ev *core.EvidenceReceipt) string {
	return readcommon.ReceiptIdentity(map[string]any{"head": ev.Head, "diff_sha256": ev.DiffSHA256})
}

func (st *state) currentEvidenceReceipt() *core.EvidenceReceipt {
	if st.evidence == nil || st.evidence.kind != evidencePresent {
		return nil
	}
	return st.evidence.receipt
}

func (st *state) evidenceInput() approval.Evidence {
	if receipt := st.currentEvidenceReceipt(); receipt != nil {
		return approval.Evidence{Receipt: receipt}
	}
	return approval.Evidence{Missing: st.evidenceAbsence()}
}

func (st *state) evidenceAbsence() string {
	if st.evidence == nil {
		return evidenceMissingSentence(st.headSHA)
	}
	switch st.evidence.kind {
	case evidenceStale:
		return evidenceStaleSentence(st.headSHA, st.evidence.recordedHead)
	case evidenceUnreadable:
		return evidenceUnreadableSentence(st.headSHA)
	default:
		return evidenceMissingSentence(st.headSHA)
	}
}

func warnEvidence(st *state) {
	warnQuoteTranslations(st)
	if st.flags.Check != "" || st.evidence == nil {
		return
	}
	switch st.evidence.kind {
	case evidencePresent:
		if st.evidence.receipt.Insufficient {
			st.warn(evidenceWarnPrefix + evidenceInsufficientDetail(st.evidence.receipt))
		}
	case evidenceStale:
		st.warn(evidenceWarnPrefix + evidenceStaleDetail(st.headSHA, st.evidence.recordedHead))
	case evidenceUnreadable:
		st.warn(evidenceWarnPrefix + evidenceUnreadableDetail(st.headSHA))
	case evidenceMissing:
		if st.evidence.recordExists {
			st.warn(evidenceWarnPrefix + evidenceMissingDetail(st.headSHA))
		}
	}
}

func warnQuoteTranslations(st *state) {
	receipt := st.currentEvidenceReceipt()
	if receipt == nil {
		return
	}
	for _, quote := range receipt.Quotes {
		if quote.Translation != "" {
			st.warn(quote.Translation)
		}
	}
}

func gateEvidenceCheck(st *state) core.GateDimension {
	dim := evidenceDimension(st)
	dim.Detail = withSharedNote(st, dim.Detail)
	return dim
}

func evidenceDimension(st *state) core.GateDimension {
	if dim, pending := pendingCrossDimension(st); pending {
		return dim
	}
	kind := evidenceMissing
	if st.evidence != nil {
		kind = st.evidence.kind
	}
	switch kind {
	case evidencePresent:
		if evidenceIsSpec(st) {
			detail := "a reviewer says a point of the issue is not met, see spec" + codedInsufficient()
			return core.GateDimension{ID: dimEvidence, Status: dimFail, Count: new(1), Detail: detail}
		}
		return gatePresentEvidence(st.evidence.receipt)
	case evidenceStale:
		detail := evidenceStaleDetail(st.headSHA, st.evidence.recordedHead)
		return core.GateDimension{ID: dimEvidence, Status: dimUnknown, Detail: detail}
	case evidenceUnreadable:
		detail := evidenceUnreadableDetail(st.headSHA)
		return core.GateDimension{ID: dimEvidence, Status: dimUnknown, Detail: detail}
	default:
		detail := evidenceMissingDetail(st.headSHA)
		return core.GateDimension{ID: dimEvidence, Status: dimUnknown, Detail: detail}
	}
}

func pendingCrossDimension(st *state) (core.GateDimension, bool) {
	if st.flags.Check == "" {
		return core.GateDimension{}, false
	}
	pending := gatePendingCross(st)
	if pending == 0 {
		return core.GateDimension{}, false
	}
	detail := pendingCrossDetail(pending)
	if st.execution.Partial() {
		detail += " (the execution is incomplete)"
	}
	return core.GateDimension{ID: dimEvidence, Status: dimFail, Count: new(pending), Detail: detail}, true
}

func gatePendingCross(st *state) int {
	threshold := core.TierRank(st.flags.Check)
	pending := 0
	for _, entry := range readcommon.VisibleFindings(st.entries) {
		if readcommon.StatusOf(entry) == statusOpen &&
			(st.flags.Category == "" || core.CategoryOf(entry) == st.flags.Category) &&
			core.TierRank(readcommon.FieldOf(entry, "severity")) <= threshold &&
			!approval.CrossEligible(entry) {
			pending++
		}
	}
	return pending
}

func pendingCrossDetail(pending int) string {
	if pending == 1 {
		return "a finding within the requested tier lacks a confirmed cross check"
	}
	return fmt.Sprintf("%d findings within the requested tier lack a confirmed cross check", pending)
}

func gatePresentEvidence(ev *core.EvidenceReceipt) core.GateDimension {
	if ev.Insufficient {
		detail := evidenceInsufficientDetail(ev)
		count := max(ev.GapCount(), 1)
		return core.GateDimension{ID: dimEvidence, Status: dimFail, Count: new(count), Detail: detail}
	}
	detail := evidenceSatisfiedDetail(ev)
	return core.GateDimension{ID: dimEvidence, Status: dimPass, Count: new(0), Detail: detail}
}

// evidenceIsSpec reports an evidence check that fails for nothing but a point
// a reviewer calls not met, which the spec line already names.
func evidenceIsSpec(st *state) bool {
	receipt := st.currentEvidenceReceipt()
	return receipt != nil && receipt.Insufficient && st.execution.SpecOnly() &&
		len(evidenceGapParts(receipt)) == 0 && (st.flags.Check == "" || gatePendingCross(st) == 0)
}

func evidenceSatisfiedDetail(ev *core.EvidenceReceipt) string {
	verified := countQuoteStatus(ev.Quotes, quoteStatusVerified)
	return fmt.Sprintf(
		"evidence checks satisfied (%d quotes verified, %d/%d hunks receipted, %d/%d spec items checked)",
		verified, ev.Receipts.Covered, ev.Receipts.Total, ev.Spec.Covered, ev.Spec.Total,
	)
}

func evidenceInsufficientDetail(ev *core.EvidenceReceipt) string {
	parts := evidenceGapParts(ev)
	if len(parts) == 0 {
		if len(ev.Gaps) > 0 {
			parts = append(parts, fmt.Sprintf("%d evidence gap(s)", ev.GapCount()))
		} else {
			parts = append(parts, core.CodeReviewInsufficient)
		}
	}
	return fmt.Sprintf("evidence checks insufficient (%s) [%s]", strings.Join(parts, ", "), core.CodeReviewInsufficient)
}

func evidenceGapParts(ev *core.EvidenceReceipt) []string {
	var parts []string
	if unv := countQuoteStatus(ev.Quotes, quoteStatusUnverified); unv > 0 {
		parts = append(parts, fmt.Sprintf("%d quote gap(s)", unv))
	}
	if missing := ev.Receipts.Total - ev.Receipts.Covered; missing > 0 {
		parts = append(parts, formatMissingHunks(missing))
	}
	if !ev.Spec.Met && ev.Spec.Total > 0 {
		parts = append(parts, fmt.Sprintf("spec coverage %d/%d below %d%%", ev.Spec.Covered, ev.Spec.Total, ev.Spec.Min))
	}
	return parts
}

func formatMissingHunks(n int) string {
	if n == 1 {
		return "1 hunk without receipt"
	}
	return fmt.Sprintf("%d hunks without receipt", n)
}

func countQuoteStatus(quotes []core.EvidenceQuote, want string) int {
	n := 0
	for i := range quotes {
		if quotes[i].Status == want {
			n++
		}
	}
	return n
}

func evidenceMissingSentence(head string) string {
	return "evidence receipt missing for head " + shortHeadLabel(head)
}

func evidenceStaleSentence(head, recorded string) string {
	return fmt.Sprintf("evidence receipt stale for head %s (recorded %s)",
		shortHeadLabel(head), shortHeadLabel(recorded))
}

func evidenceUnreadableSentence(head string) string {
	return "evidence receipt unreadable for head " + shortHeadLabel(head)
}

func evidenceMissingDetail(head string) string {
	return evidenceMissingSentence(head) + codedInsufficient()
}

func evidenceStaleDetail(head, recorded string) string {
	return evidenceStaleSentence(head, recorded) + codedInsufficient()
}

func evidenceUnreadableDetail(head string) string {
	return evidenceUnreadableSentence(head) + codedInsufficient()
}

func codedInsufficient() string {
	return " [" + core.CodeReviewInsufficient + "]"
}

func shortHeadLabel(sha string) string {
	if sha == "" {
		return "unknown"
	}
	return readcommon.ShortSHA(sha)
}

package core

import (
	"fmt"
	"strings"
)

// CodeReviewInsufficient names the refusal emitted when evidence checks leave
// open gaps.
const CodeReviewInsufficient = "review-insufficient"

const (
	quoteReasonTextDiffers       = "text-differs"
	quoteReasonRangeInvalid      = "range-invalid"
	quoteReasonDeletedLine       = "deleted-line"
	quoteReasonRangeCrossesHunks = "range-crosses-hunks"
)

// EvidenceReceipt is the deterministic evidence verification summary stored
// on record.json.
type EvidenceReceipt struct { //nolint:govet // field order is the published property order
	Head         string           `json:"head"`
	DiffSHA256   string           `json:"diff_sha256"`
	Reviewed     string           `json:"reviewed,omitempty"`
	Quotes       []EvidenceQuote  `json:"quotes,omitempty"`
	Gaps         []string         `json:"gaps,omitempty"`
	GapsOmitted  int              `json:"gaps_omitted,omitempty" min:"0"`
	Receipts     EvidenceReceipts `json:"receipts"`
	Spec         EvidenceSpec     `json:"spec"`
	Diagram      *EvidenceDiagram `anyOf:"null"                  json:"diagram,omitempty" optional:"true"`
	Insufficient bool             `json:"insufficient"`
	// ExecutionOnly is set on an insufficient receipt whose one blocker is the
	// cross checks: the digest of the review.json it was recorded from. A reader
	// works that part out again from today's findings, and only while that same
	// review is in the bundle. Another run says nothing about this receipt.
	ExecutionOnly string `json:"execution_only,omitempty"`
}

// GapCount is every gap the check found, including those the list omitted.
func (r *EvidenceReceipt) GapCount() int { return len(r.Gaps) + r.GapsOmitted }

// EvidenceDiagram is the settled disposition of the review's behavioral
// diagram.
type EvidenceDiagram struct { //nolint:govet // field order is the published property order
	Type     string `enum:"sequence|state|flow" json:"type,omitempty"`
	Title    string `json:"title,omitempty"`
	Supplied int    `json:"supplied"            min:"0"`
	Verified int    `json:"verified"            min:"0"`
	Dropped  int    `json:"dropped"             min:"0"`
	Omitted  string `json:"omitted,omitempty"`
}

// EvidenceQuote records one finding's deterministic quote-check outcome.
type EvidenceQuote struct {
	Path        string `json:"path"`
	Side        string `enum:"RIGHT|LEFT"            json:"side"`
	Status      string `enum:"verified|unverified"   json:"status"`
	Reason      string `json:"reason,omitempty"`
	Translation string `json:"translation,omitempty"`
	Line        int    `json:"line"                  min:"0"`
}

// EvidenceReceipts summarizes changed-hunk reading receipt coverage.
type EvidenceReceipts struct {
	Total    int  `json:"total"    min:"0"`
	Covered  int  `json:"covered"  min:"0"`
	Exempt   int  `json:"exempt"   min:"0"`
	Complete bool `json:"complete"`
}

// EvidenceSpec summarizes specification checklist verification coverage.
type EvidenceSpec struct {
	Total   int  `json:"total"   min:"0"`
	Covered int  `json:"covered" min:"0"`
	Min     int  `json:"min"     min:"0"`
	Met     bool `json:"met"`
}

// SpecFailure is one spec check that withholds approval.
type SpecFailure struct {
	Status string
	Item   string
}

// InsufficientRefusal returns a typed review-insufficient refusal carrying
// the open evidence problems.
func InsufficientRefusal(reason string, problems []Problem) *RefusalError {
	msg := strings.TrimSpace(reason)
	if msg == "" {
		msg = "evidence checks insufficient"
	}
	return &RefusalError{
		Code:     CodeReviewInsufficient,
		Message:  Msgf("%s", msg),
		Problems: problems,
	}
}

// QuoteProblemCode maps a quote-verification failure reason to its published
// problem code.
func QuoteProblemCode(reason string) string {
	switch reason {
	case "":
		return ""
	case quoteReasonTextDiffers, quoteReasonDeletedLine, quoteReasonRangeCrossesHunks, quoteReasonRangeInvalid:
		return ProblemCodeQuoteMismatch
	default:
		return ProblemCodeQuoteNotCheckable
	}
}

// ReceiptMissingProblem builds the published problem for a non-exempt
// changed hunk that carries no matched reading receipt.
func ReceiptMissingProblem(hunk string) Problem {
	return Problem{
		Path:    "$.receipts",
		Code:    ProblemCodeReceiptMissing,
		Level:   ProblemLevelError,
		Message: fmt.Sprintf("hunk %s has no matched receipt", hunk),
		Fix:     fmt.Sprintf(`add {"hunk":%q,"quote":"<exact line from that hunk>"}`, hunk),
	}
}

// SpecCheckMissingProblem builds the published problem for an enumerated
// specification item that has no matching spec_checks entry.
func SpecCheckMissingProblem(index int, item string) Problem {
	return Problem{
		Path:    "$.spec_checks",
		Code:    ProblemCodeSpecCheckMissing,
		Level:   ProblemLevelError,
		Message: fmt.Sprintf("spec item %d (%q) has no check", index, item),
		Fix:     "add a spec_checks[] entry quoting that item",
	}
}

// SpecCheckUnmetProblem builds the published problem for a spec check that
// reports a requirement nothing implements.
func SpecCheckUnmetProblem(index int, item string) Problem {
	return Problem{
		Path:    fmt.Sprintf("$.spec_checks[%d].status", index),
		Code:    ProblemCodeSpecCheckUnmet,
		Level:   ProblemLevelError,
		Message: fmt.Sprintf("spec check %d (%q) is unmet", index, item),
		Fix:     "implement the requirement, or record n/a with a note saying why it does not apply",
	}
}

// SpecNoteMissingProblem builds the published problem for an `unmet` row that
// carries no note.
func SpecNoteMissingProblem(index int) Problem {
	return Problem{
		Path:    fmt.Sprintf("$.spec_checks[%d].note", index),
		Code:    ProblemCodeSpecNoteMissing,
		Level:   ProblemLevelError,
		Message: fmt.Sprintf("spec check %d is unmet and carries no note", index),
		Fix:     `add "note" saying what is missing`,
	}
}

// SpecNAUnjustifiedProblem builds the published problem for an `n/a` row that
// carries no note.
func SpecNAUnjustifiedProblem(index int) Problem {
	return Problem{
		Path:    fmt.Sprintf("$.spec_checks[%d].note", index),
		Code:    ProblemCodeSpecNAUnjustified,
		Level:   ProblemLevelWarning,
		Message: fmt.Sprintf("spec check %d is n/a and carries no note", index),
		Fix:     `add "note" saying why the item does not apply`,
	}
}

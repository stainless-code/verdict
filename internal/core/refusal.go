package core

import (
	"maps"
	"regexp"
	"slices"
)

// RefusalError is a typed refusal: machine code plus human message. It is
// the only error type the command layer renders; matching uses [errors.As].
// Warnings carries the warnings accumulated before the refusal so the
// adapter's envelope stays byte-identical to a success run's warning list.
// Candidates carries the fetch diff-too-large narrowing suggestions the
// refusal owns on the diagnostic stream (nil on every other verb, so the
// envelope stays byte-identical); the adapter copies them onto the runner
// before rendering. RetryAt carries the RFC 3339 time a retryable refusal
// becomes due (empty on every non-retryable refusal, so the envelope key
// stays dropped). AgentUsageLimited and SnapshotTimedOut refine launch hints.
// ContextStopped records that the context ending is what stopped a post.
// SliceOffered marks an over-cap diff that a chunked re-fetch would slice.
// ResumeBlocked suppresses a resume suggestion when the bundle fails the
// resume checks, and RestoreInput names the input a resume waits for instead.
// PatchApplied marks a patch-stale refusal of a patch every file already holds.
// ReservedNamespace marks a bad-pack refusal of a pack named into verdict/.
// JobObjectCode is the Win32 error of a launch Windows refused
// for want of a job object, 0 otherwise.
type RefusalError struct {
	Code              string
	Message           string
	RetryAt           string
	RestoreInput      string
	Warnings          []string
	Candidates        []any
	Problems          []Problem
	ProblemsTruncated int
	JobObjectCode     uint32
	AgentUsageLimited bool
	SnapshotTimedOut  bool
	ResumeBlocked     bool
	ContextStopped    bool
	SliceOffered      bool
	PatchApplied      bool
	ReservedNamespace bool
}

// Error implements error.
func (e *RefusalError) Error() string { return e.Code + ": " + e.Message }

// ValidateAttributionPlaceholders requires every {name} placeholder in text
// to come from the v1 inventory, scanned in appearance order.
func ValidateAttributionPlaceholders(text, source string) *RefusalError {
	for _, ph := range placeholderRe.FindAllString(text, -1) {
		switch ph {
		case "{version}", "{tier}", "{product_url}", "{files_reviewed}",
			"{head_sha_short}", "{model}", "{cost}", "{attribution}":
		default:
			return &RefusalError{Code: codeBadSettings, Message: Msgf(msgPlaceholder, source, ph)}
		}
	}
	return nil
}

// codeBadSettings is the refusal code for a malformed settings file or an
// unknown attribution placeholder. [refusalCodes] spells it out again because
// the registry is data rendered into a client type, not a lookup table.
const codeBadSettings = "bad-settings"

// placeholderRe matches one {name} attribution placeholder.
var placeholderRe = regexp.MustCompile(`\{[A-Za-z_][A-Za-z0-9_]*\}`)

// msgPlaceholder is the frozen unknown-placeholder message.
const msgPlaceholder = "%s carries unknown placeholder '%s' (want one of {version}, {tier}, " +
	"{product_url}, {files_reviewed}, {head_sha_short}, {model}, {cost}, {attribution})"

// Review-input problem codes. They publish the checker's enum in
// envelope.schema.json and are never the envelope's error.code, which stays
// bad-review-input.
const (
	ProblemCodeInvalidJSON         = "invalid-json"
	ProblemCodeWrongType           = "wrong-type"
	ProblemCodeMissingField        = "missing-field"
	ProblemCodeBadEnum             = "bad-enum"
	ProblemCodeOutOfRange          = "out-of-range"
	ProblemCodePathNotInDiff       = "path-not-in-diff"
	ProblemCodeUnknownField        = "unknown-field"
	ProblemCodeAnchorOutsideHunk   = "anchor-outside-hunk"
	ProblemCodeRigorUnset          = "rigor-unset"
	ProblemCodeNormalizedFence     = "normalized-fence"
	ProblemCodeNormalizedExtracted = "normalized-extracted"
	ProblemCodeScalarToArray       = "scalar-to-array"
	ProblemCodeKeyAlias            = "key-alias"
	ProblemCodeEnumSynonym         = "enum-synonym"
	ProblemCodeNormalizedTrivia    = "normalized-trivia"
	ProblemCodeRiskStaleHead       = "risk-stale-head"
	// ProblemCodeEmptyFindingsNeedsSummary refuses a finished clean review
	// that never replaced the directive's empty placeholder.
	ProblemCodeEmptyFindingsNeedsSummary = "empty-findings-needs-summary"
	ProblemCodeQuoteMismatch             = "quote-mismatch"
	ProblemCodeQuoteNotCheckable         = "quote-not-checkable"
	ProblemCodeReceiptMissing            = "receipt-missing"
	ProblemCodeReceiptHunkUnknown        = "receipt-hunk-unknown"
	ProblemCodeReceiptMismatch           = "receipt-mismatch"
	ProblemCodeSpecItemUnknown           = "spec-item-unknown"
	ProblemCodeSpecCheckMissing          = "spec-check-missing"
	ProblemCodeSpecCheckUnmet            = "spec-check-unmet"
	ProblemCodeSpecNoteMissing           = "spec-note-missing"
	ProblemCodeSpecNAUnjustified         = "spec-na-unjustified"
	ProblemCodeSpecEvidenceNotCode       = "spec-evidence-not-code"
	ProblemCodeSpecEvidenceMismatch      = "spec-evidence-mismatch"
	// ProblemCodeDiagramInvalid reports a malformed optional `diagram` block.
	// It is a warning: a diagram is decoration, so a defect in it is reported
	// and never withholds approval.
	ProblemCodeDiagramInvalid = "diagram-invalid"
	// ProblemCodeCoverageIncomplete is `run --require-coverage`'s repair item:
	// the diff-coverage attestation record --require-coverage would refuse.
	ProblemCodeCoverageIncomplete = "coverage-incomplete"
	// ProblemCodeExecutionIncomplete reports a gap in two-finder evidence.
	ProblemCodeExecutionIncomplete = "execution-incomplete"

	ProblemLevelError   = "error"
	ProblemLevelWarning = "warning"
)

// Problem is one CheckReview finding: its JSONPath in the agent's file, the
// published code, the level, the message, the exact fix, and an optional
// example of the accepted shape.
type Problem struct { //nolint:govet // field order is the published property order
	Path string `json:"path"`
	//nolint:revive // published enum tag exceeds the line limit
	Code    string `enum:"anchor-outside-hunk|bad-enum|coverage-incomplete|diagram-invalid|empty-findings-needs-summary|enum-synonym|execution-incomplete|invalid-json|key-alias|missing-field|normalized-extracted|normalized-fence|normalized-trivia|out-of-range|path-not-in-diff|quote-mismatch|quote-not-checkable|receipt-hunk-unknown|receipt-mismatch|receipt-missing|rigor-unset|risk-stale-head|scalar-to-array|spec-check-missing|spec-check-unmet|spec-evidence-mismatch|spec-evidence-not-code|spec-item-unknown|spec-na-unjustified|spec-note-missing|unknown-field|wrong-type" json:"code"`
	Level   string `enum:"error|warning"                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      json:"level"` //nolint:revive // published enum tag exceeds the line limit
	Message string `json:"message"`
	Fix     string `json:"fix"`
	Example any    `json:"example,omitempty"`
}

// problemCodeLevels is the closed code set with the level each code normally
// carries. --strict and controls strict_input promote every warning.
var problemCodeLevels = map[string]string{
	ProblemCodeInvalidJSON:               ProblemLevelError,
	ProblemCodeWrongType:                 ProblemLevelError,
	ProblemCodeMissingField:              ProblemLevelError,
	ProblemCodeBadEnum:                   ProblemLevelError,
	ProblemCodeOutOfRange:                ProblemLevelError,
	ProblemCodePathNotInDiff:             ProblemLevelError,
	ProblemCodeUnknownField:              ProblemLevelWarning,
	ProblemCodeAnchorOutsideHunk:         ProblemLevelWarning,
	ProblemCodeRigorUnset:                ProblemLevelWarning,
	ProblemCodeNormalizedFence:           ProblemLevelWarning,
	ProblemCodeNormalizedExtracted:       ProblemLevelWarning,
	ProblemCodeScalarToArray:             ProblemLevelWarning,
	ProblemCodeKeyAlias:                  ProblemLevelWarning,
	ProblemCodeEnumSynonym:               ProblemLevelWarning,
	ProblemCodeNormalizedTrivia:          ProblemLevelWarning,
	ProblemCodeRiskStaleHead:             ProblemLevelWarning,
	ProblemCodeEmptyFindingsNeedsSummary: ProblemLevelError,
	ProblemCodeQuoteMismatch:             ProblemLevelError,
	ProblemCodeQuoteNotCheckable:         ProblemLevelError,
	ProblemCodeReceiptMissing:            ProblemLevelError,
	ProblemCodeReceiptHunkUnknown:        ProblemLevelError,
	ProblemCodeReceiptMismatch:           ProblemLevelError,
	ProblemCodeSpecItemUnknown:           ProblemLevelError,
	ProblemCodeSpecCheckMissing:          ProblemLevelError,
	ProblemCodeSpecCheckUnmet:            ProblemLevelError,
	ProblemCodeSpecNoteMissing:           ProblemLevelError,
	ProblemCodeSpecNAUnjustified:         ProblemLevelWarning,
	ProblemCodeSpecEvidenceNotCode:       ProblemLevelError,
	ProblemCodeSpecEvidenceMismatch:      ProblemLevelError,
	ProblemCodeDiagramInvalid:            ProblemLevelWarning,
	ProblemCodeCoverageIncomplete:        ProblemLevelError,
	ProblemCodeExecutionIncomplete:       ProblemLevelError,
}

// ProblemCodes returns the published problem-code enum in lexical order.
func ProblemCodes() []string {
	return slices.Sorted(maps.Keys(problemCodeLevels))
}

// ProblemCodeLevel reports the default level for a published problem code,
// or "" for an unknown code.
func ProblemCodeLevel(code string) string { return problemCodeLevels[code] }

// CheckSummary describes what a clean dry run would record: how many findings
// the document carries and how many anchors would leave the inline set for the
// rendered body.
type CheckSummary struct {
	Findings           int `json:"findings"              min:"0"`
	AnchorsMovedToBody int `json:"anchors_moved_to_body" min:"0"`
}

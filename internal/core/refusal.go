package core

import (
	"maps"
	"regexp"
	"slices"
)

// RefusalError is a typed refusal: machine code plus human message. It is
// the only error type the command layer renders; matching uses [errors.As].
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
	NoCommit          bool
	// SandboxMissing marks a review sandbox that this machine, or the agent on
	// it, does not have at all. Only then may a hint name the way without one.
	SandboxMissing bool
	// SecretsUnhidden marks a sandbox that could not hide a file of the checkout.
	SecretsUnhidden bool
	// ChunksMissing marks missing coverage of a bundle split into chunks.
	ChunksMissing bool
	// ReviewRunning marks an unfinished review whose reviewer may still be at work.
	ReviewRunning bool
	// CostUnknown marks a cost limit that cannot be held because a launch did not
	// say what it cost. A higher one helps as little.
	CostUnknown bool
	// ReviewersUnfinished marks a two-finder run in which an agent failed.
	ReviewersUnfinished bool
	// ResumeOffered marks a review that `run --resume` can finish.
	ResumeOffered bool
	// RunAgain marks a review that only a run from its start can finish.
	RunAgain bool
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

const codeBadSettings = "bad-settings"

var placeholderRe = regexp.MustCompile(`\{[A-Za-z_][A-Za-z0-9_]*\}`)

const msgPlaceholder = "%s carries unknown placeholder '%s' (want one of {version}, {tier}, " +
	"{product_url}, {files_reviewed}, {head_sha_short}, {model}, {cost}, {attribution})"

// Review-input problem codes.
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
	// that kept the directive's empty placeholder.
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
	ProblemCodeDiagramInvalid = "diagram-invalid"
	// ProblemCodeCoverageIncomplete is `run --require-coverage`'s repair item.
	ProblemCodeCoverageIncomplete = "coverage-incomplete"
	// ProblemCodeExecutionIncomplete reports a gap in two-finder evidence.
	ProblemCodeExecutionIncomplete = "execution-incomplete"

	ProblemLevelError   = "error"
	ProblemLevelWarning = "warning"
)

// Problem is one CheckReview finding.
type Problem struct { //nolint:govet // field order is the published property order
	Path string `json:"path"`
	//nolint:revive // published enum tag exceeds the line limit
	Code    string `enum:"anchor-outside-hunk|bad-enum|coverage-incomplete|diagram-invalid|empty-findings-needs-summary|enum-synonym|execution-incomplete|invalid-json|key-alias|missing-field|normalized-extracted|normalized-fence|normalized-trivia|out-of-range|path-not-in-diff|quote-mismatch|quote-not-checkable|receipt-hunk-unknown|receipt-mismatch|receipt-missing|rigor-unset|risk-stale-head|scalar-to-array|spec-check-missing|spec-check-unmet|spec-evidence-mismatch|spec-evidence-not-code|spec-item-unknown|spec-na-unjustified|spec-note-missing|unknown-field|wrong-type" json:"code"`
	Level   string `enum:"error|warning"                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      json:"level"` //nolint:revive // published enum tag exceeds the line limit
	Message string `json:"message"`
	Fix     string `json:"fix"`
	Example any    `json:"example,omitempty"`
}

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

// CheckSummary describes what a clean dry run would record.
type CheckSummary struct {
	Findings           int `json:"findings"              min:"0"`
	AnchorsMovedToBody int `json:"anchors_moved_to_body" min:"0"`
}

package recordcore

import (
	"errors"
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	msgCoverageWarn    = "coverage: %d%% of " + coverage.Basis + " attested (%d/%d; %d file(s) with gaps)"
	msgCoverageLine    = "> ⚠️ coverage: %d%% of changed lines attested (unattested: %s)"
	msgCoverageAbsent  = "coverage-incomplete: no coverage[] attestation in review.json on a non-chunked bundle"
	msgCoverageGap     = "coverage-incomplete: %d%% of " + msgCoverageBasis + " attested (%d/%d); unattested: %s"
	msgChunksAbsent    = "coverage-incomplete: no chunks[] attestation in review.json on a chunked bundle (%d chunk(s))"
	msgNoCoverage      = "review.json has no \"coverage\""
	msgNothingMeasured = "review.json has no \"coverage\"; nothing here has lines to measure, so say that with \"coverage\": []"
	msgNoChunks        = "review.json names none of the %d chunk(s) in \"chunks\""
	msgCoverageBasis   = coverage.Basis
	msgCoverageMore    = " +%d more"
	lineGapCap         = 3
	msgGapCap          = 5
)

func (st *state) evaluateCoverage() error {
	sum, warns, ref := coverage.Evaluate(st.dir, st.review, readcommon.Generated)
	for _, w := range warns {
		st.warn(w)
	}
	if sum.Chunked && (st.requireCoverage || coverage.Present(st.review)) {
		st.warn(coverage.ChunkWarning)
	}
	if ref != nil {
		return ref //nolint:wrapcheck // typed refusal passes through unchanged
	}
	st.coverage = &sum
	if !st.requireCoverage {
		return nil
	}
	return st.requiredCoverage(&sum)
}

func (st *state) requiredCoverage(sum *coverage.Summary) error {
	if !sum.Chunked {
		return st.coverageGate(sum)
	}
	if gate := chunkGate(sum); gate != nil {
		return gate
	}
	return nil
}

// CoverageGate is record --require-coverage's refusal for one bundle and its
// raw review bytes, nil when record would accept the attestation. On a chunked
// bundle it also requires the chunks[] attestation the default gate grades,
// which record itself only warns about. A document that does not decode to an
// object passes here.
func CoverageGate(dir string, review []byte) *core.RefusalError {
	normalized, _ := NormalizeReview(review)
	obj, ok := normalizedObject(normalized).(*jq.Obj)
	if !ok {
		return nil
	}
	sum, _, ref := coverage.Evaluate(dir, obj, readcommon.Generated)
	if ref != nil {
		return ref
	}
	if sum.Chunked {
		return chunkGate(&sum)
	}
	if err := (&state{}).coverageGate(&sum); err != nil {
		if gate, ok := errors.AsType[*core.RefusalError](err); ok {
			return gate
		}
	}
	return nil
}

// MissingCoverage says what keeps an approval from the yes the gate would give,
// empty when nothing does.
func MissingCoverage(sum *coverage.Summary) string {
	chunked := sum != nil && sum.Chunked
	got := coverage.Grade(chunked, sum.Receipt(), sum.ChunkReceipt())
	switch {
	case got.Status == coverage.GradePass:
		return ""
	case chunked && sum.ChunksAttested == 0:
		return fmt.Sprintf(msgNoChunks, sum.Chunks)
	case chunked:
		return got.Detail
	case got.Status == coverage.GradeUnknown && (sum == nil || sum.Total == 0):
		return msgNothingMeasured
	case got.Status == coverage.GradeUnknown:
		return msgNoCoverage
	}
	return strings.TrimPrefix(coverageGapMessage(sum), coverage.CodeIncomplete+": ")
}

func chunkGate(sum *coverage.Summary) *core.RefusalError {
	if sum.Chunks == 0 || sum.ChunksAttested > 0 {
		return nil
	}
	return &core.RefusalError{Code: coverage.CodeIncomplete, Message: core.Msgf(msgChunksAbsent, sum.Chunks), ChunksMissing: true}
}

func (st *state) coverageGate(sum *coverage.Summary) error {
	if sum.Total == 0 {
		return nil
	}
	if !sum.Present {
		return &core.RefusalError{Code: coverage.CodeIncomplete, Message: msgCoverageAbsent}
	}
	if !sum.Complete() {
		return &core.RefusalError{Code: coverage.CodeIncomplete, Message: core.Msgf("%s", coverageGapMessage(sum))}
	}
	return nil
}

func coverageGapMessage(sum *coverage.Summary) string {
	percent := 0
	if sum.Percent != nil {
		percent = *sum.Percent
	}
	return fmt.Sprintf(msgCoverageGap, percent, sum.Attested, sum.Total, untrusted.Line(gapList(sum, msgGapCap)))
}

func gapList(sum *coverage.Summary, limit int) string {
	var parts []string
	for i, g := range sum.Unattested {
		if i == limit {
			break
		}
		parts = append(parts, g.File+":"+g.Ranges)
	}
	out := strings.Join(parts, ", ")
	if rest := len(sum.Unattested) - limit; rest > 0 {
		out += fmt.Sprintf(msgCoverageMore, rest)
	}
	return out
}

func incrementalSuffix(sum *coverage.Summary) string {
	if sum != nil && sum.Incremental && sum.PriorLines > 0 {
		return " (incremental)"
	}
	return ""
}

// AppendCoverageLine inserts the one machine-built coverage line before the
// footer. An absent attestation and a complete one add nothing.
func AppendCoverageLine(body string, sum *coverage.Summary) string {
	if sum == nil || sum.Chunked || !sum.Present || sum.Complete() || !sum.Measured() {
		return body
	}
	percent := 0
	if sum.Percent != nil {
		percent = *sum.Percent
	}
	line := fmt.Sprintf(msgCoverageLine, percent, untrusted.InlineProse(gapList(sum, lineGapCap))) + incrementalSuffix(sum)
	return body + "\n\n" + line
}

func (st *state) reportCoverage() {
	sum := st.coverage
	if sum == nil || sum.Chunked || !sum.Present || sum.Complete() || !sum.Measured() {
		return
	}
	percent := 0
	if sum.Percent != nil {
		percent = *sum.Percent
	}
	st.warn(fmt.Sprintf(msgCoverageWarn, percent, sum.Attested, sum.Total, len(sum.Unattested)) + incrementalSuffix(sum))
}

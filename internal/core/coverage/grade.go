package coverage

import (
	"fmt"
	"strconv"

	"github.com/stainless-code/verdict/internal/core"
)

// The answers of [Grade]. They are the statuses of a gate dimension.
const (
	GradePass    = "pass"
	GradeFail    = "fail"
	GradeUnknown = "unknown"
)

// Grading is the answer to one question: does the review say that it read the
// whole change? Only a pass is a yes.
type Grading struct {
	Count  *int
	Status string
	Detail string
}

// Grade answers for the gate, which reads a stored receipt, and for an
// approval, which reads the review it is about to post. A review that says
// nothing is unknown, also when nothing in the change can be measured: an empty
// coverage[] is how it says so.
func Grade(chunked bool, sum *core.CoverageSummary, chunks *core.ChunkCoverage) Grading {
	if chunked {
		return gradeChunks(chunks)
	}
	switch {
	case sum == nil:
		return Grading{Status: GradeUnknown, Detail: "no coverage[] attestation"}
	case sum.Total == 0:
		return Grading{Status: GradePass, Detail: unmeasuredDetail(sum.Exempt), Count: new(0)}
	}
	percent := 0
	if sum.Percent != nil {
		percent = *sum.Percent
	}
	lines := fmt.Sprintf(" (%d/%d lines)", sum.Attested, sum.Total)
	if sum.Gaps > 0 || percent < percentTotal {
		detail := fmt.Sprintf("%d unattested range(s) at %d%% of %s%s", sum.Gaps, percent, Basis, lines)
		return Grading{Status: GradeFail, Detail: detail, Count: new(sum.Gaps)}
	}
	return Grading{Status: GradePass, Detail: strconv.Itoa(percentTotal) + "% of " + Basis + " attested" + lines, Count: new(0)}
}

func gradeChunks(chunks *core.ChunkCoverage) Grading {
	switch {
	case chunks == nil:
		return Grading{Status: GradeUnknown, Detail: "no chunk attestation"}
	case chunks.Total == 0:
		return Grading{Status: GradeUnknown, Detail: "stored chunk attestation names no chunk to grade"}
	case chunks.Attested < chunks.Total:
		missing := chunks.Total - chunks.Attested
		return Grading{Status: GradeFail, Detail: fmt.Sprintf("%d of %d chunk(s) unattested", missing, chunks.Total), Count: new(missing)}
	}
	return Grading{Status: GradePass, Detail: fmt.Sprintf("%d/%d chunk(s) attested", chunks.Attested, chunks.Total), Count: new(0)}
}

func unmeasuredDetail(exempt int) string {
	if exempt > 0 {
		return "nothing changed to measure (" + strconv.Itoa(exempt) + " file(s) exempt)"
	}
	return "nothing changed to measure"
}

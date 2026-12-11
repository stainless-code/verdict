package run

import (
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

const coverageParagraph = "This run requires the coverage attestation the findings contract describes, " +
	"checked the way record --require-coverage checks it: a gap is sent back for repair, and a review " +
	"that still lacks it is refused coverage-incomplete."

const coverageFix = `stamp top-level "coverage": [{"file": "...", "ranges": "1-240"}] for every changed ` +
	`file, attesting every changed line you read ("ranges": "all" for a whole file)`

func withCoverage(dir string, review []byte, check recordcore.CheckResult) recordcore.CheckResult {
	gate := recordcore.CoverageGate(dir, review)
	switch {
	case gate == nil:
		return check
	case gate.Code != coverage.CodeIncomplete && check.ShapeErrors() > 0:
		return check
	case gate.Code != coverage.CodeIncomplete && len(gate.Problems) > 0:
		listed, omitted := core.ListProblems(append(check.Problems, gate.Problems...))
		check.Problems = listed
		check.Errors += len(gate.Problems) + gate.ProblemsTruncated
		check.Truncated += gate.ProblemsTruncated + omitted
		return check
	}
	listed, omitted := core.ListProblems(append(check.Problems, core.Problem{
		Path: "$." + coverage.Field, Code: core.ProblemCodeCoverageIncomplete, Level: core.ProblemLevelError,
		Message: gate.Message, Fix: coverageFix,
	}))
	check.Problems = listed
	check.Errors++
	check.Truncated += omitted
	return check
}

func coverageRefusal(check recordcore.CheckResult, note string) *core.RefusalError {
	if check.Evidence != nil && check.Evidence.Errors > 0 {
		return nil
	}
	msg := onlyCoverageError(check)
	if msg == "" {
		return nil
	}
	return coverageMessageRefusal(msg, note)
}

func coverageGapRefusal(check recordcore.CheckResult, note string) *core.RefusalError {
	for i := range check.Problems {
		if problem := check.Problems[i]; problem.Level == core.ProblemLevelError &&
			problem.Code == core.ProblemCodeCoverageIncomplete {
			return coverageMessageRefusal(problem.Message, note)
		}
	}
	return nil
}

func coverageMessageRefusal(msg, note string) *core.RefusalError {
	if note != "" {
		msg = note + ": " + msg
	}
	return &core.RefusalError{Code: coverage.CodeIncomplete, Message: core.Msgf("%s", core.Trusted(msg))}
}

func onlyCoverageError(check recordcore.CheckResult) string {
	msg, found := "", 0
	for i := range check.Problems {
		if p := &check.Problems[i]; p.Level == core.ProblemLevelError && p.Code == core.ProblemCodeCoverageIncomplete {
			msg = p.Message
			found++
		}
	}
	if found != check.Errors {
		return ""
	}
	return msg
}

func withoutCoverage(check recordcore.CheckResult) recordcore.CheckResult {
	kept := withoutCoverageProblems(check.Problems)
	check.Errors -= len(check.Problems) - len(kept)
	check.Problems = kept
	return check
}

func withoutCoverageProblems(problems []core.Problem) []core.Problem {
	kept := make([]core.Problem, 0, len(problems))
	for i := range problems {
		if problems[i].Code != core.ProblemCodeCoverageIncomplete {
			kept = append(kept, problems[i])
		}
	}
	return kept
}

func (c *coordinator) unionCoverageRefusal() *core.RefusalError {
	if !c.st.req.RequireCoverage {
		return nil
	}
	return recordcore.CoverageGate(c.dir, coordinatorBytes(c.review))
}

package run

import (
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

// coverageParagraph is the directive's up-front statement that this run
// enforces the attestation the findings contract asks for, so a first attempt
// usually carries it instead of spending a repair round. The shape stays in
// the contract.
const coverageParagraph = "This run requires the coverage attestation the findings contract describes, " +
	"checked the way record --require-coverage checks it: a gap is sent back for repair, and a review " +
	"that still lacks it is refused coverage-incomplete."

// coverageFix is the repair item's fix text, the coverage-incomplete hint's
// shape.
const coverageFix = `stamp top-level "coverage": [{"file": "...", "ranges": "1-240"}] for every changed ` +
	`file, attesting every changed line you read ("ranges": "all" for a whole file)`

// withCoverage folds record --require-coverage's gate into one round's check:
// the gap becomes an error the repair round names, so the agent fixes it
// before record would refuse the review. A malformed attestation is the
// evaluator's bad-review-input, whose problems the shape check already
// reports; they are added only when the shape check let them through. Every
// arm that grows the list re-lists it through the cap, so the gap counts
// toward the overflow like any other problem instead of pushing a list past
// the bound its reader relies on.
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

// coverageRefusal is the refusal a run ends with when the coverage gap is
// the only error left: coverage-incomplete with record's own message, so the
// run refuses exactly as record --require-coverage would. note, when set,
// leads the message (the no-progress stop). Any other error left keeps its
// own refusal.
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

// coverageGapRefusal is the coverage item's refusal whether or not other errors
// sit beside it. coverageRefusal yields to those errors so each keeps its own
// code; this is the fallback for a review they leave standing, where the
// attestation record --require-coverage would refuse is still owed.
func coverageGapRefusal(check recordcore.CheckResult, note string) *core.RefusalError {
	for i := range check.Problems {
		if problem := check.Problems[i]; problem.Level == core.ProblemLevelError &&
			problem.Code == core.ProblemCodeCoverageIncomplete {
			return coverageMessageRefusal(problem.Message, note)
		}
	}
	return nil
}

// coverageMessageRefusal is the coverage-incomplete refusal record's own
// message describes, led by note when the loop has one. Both halves are
// verdict's own text: the note is composed here and the message is record's,
// already built with Msgf.
func coverageMessageRefusal(msg, note string) *core.RefusalError {
	if note != "" {
		msg = note + ": " + msg
	}
	return &core.RefusalError{Code: coverage.CodeIncomplete, Message: core.Msgf("%s", core.Trusted(msg))}
}

// onlyCoverageError is the coverage item's message when every error check
// counts is a coverage item, "" otherwise. It compares against the count
// because the list is capped.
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

// withoutCoverage is check with the coverage items taken out, for choosing
// the refusal when other errors remain: a shape error or an evidence gap
// keeps its own code, and the coverage item never turns an evidence refusal
// into a shape one.
func withoutCoverage(check recordcore.CheckResult) recordcore.CheckResult {
	kept := withoutCoverageProblems(check.Problems)
	check.Errors -= len(check.Problems) - len(kept)
	check.Problems = kept
	return check
}

// withoutCoverageProblems is problems without the coverage items, so a
// refusal's count and its problem list agree.
func withoutCoverageProblems(problems []core.Problem) []core.Problem {
	kept := make([]core.Problem, 0, len(problems))
	for i := range problems {
		if problems[i].Code != core.ProblemCodeCoverageIncomplete {
			kept = append(kept, problems[i])
		}
	}
	return kept
}

// unionCoverageRefusal is the two-finder run's coverage verdict on the
// union it derived: record --require-coverage's refusal for the aggregate,
// raised before any cross-check spends. Each finder's own gap was only a
// repair item; the union's is the run's.
func (c *coordinator) unionCoverageRefusal() *core.RefusalError {
	if !c.st.req.RequireCoverage {
		return nil
	}
	return recordcore.CoverageGate(c.dir, coordinatorBytes(c.review))
}

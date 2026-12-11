package recordcore

import (
	"slices"

	"github.com/stainless-code/verdict/internal/core"
)

func countErrors(problems []Problem) int {
	n := 0
	for i := range problems {
		if problems[i].Level == core.ProblemLevelError {
			n++
		}
	}
	return n
}

func newEvidenceCheck(receipt *core.EvidenceReceipt, every []Problem) *EvidenceCheck {
	check := &EvidenceCheck{Receipt: receipt}
	check.take(every)
	return check
}

func (c *EvidenceCheck) take(every []Problem) {
	c.Problems, c.Truncated = core.ListProblems(every)
	c.Errors = countErrors(every)
	c.every = every
}

// Demote returns a copy with every problem match picks lowered to a warning.
func (c *EvidenceCheck) Demote(match func(*Problem) bool) *EvidenceCheck {
	next := *c
	if c.every != nil {
		every, _ := demoted(c.every, match)
		next.take(every)
		return &next
	}
	listed, errors := demoted(c.Problems, match)
	next.Problems = listed
	next.Errors -= errors
	return &next
}

func demoted(problems []Problem, match func(*Problem) bool) (lowered []Problem, errors int) {
	lowered = slices.Clone(problems)
	for i := range lowered {
		if !match(&lowered[i]) {
			continue
		}
		if lowered[i].Level == core.ProblemLevelError {
			errors++
		}
		lowered[i].Level = core.ProblemLevelWarning
	}
	return lowered, errors
}

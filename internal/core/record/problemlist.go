package recordcore

import (
	"slices"

	"github.com/stainless-code/verdict/internal/core"
)

// countErrors counts the error-level problems in one list.
func countErrors(problems []Problem) int {
	n := 0
	for i := range problems {
		if problems[i].Level == core.ProblemLevelError {
			n++
		}
	}
	return n
}

// newEvidenceCheck builds the check's evidence half over every problem the pass
// found.
func newEvidenceCheck(receipt *core.EvidenceReceipt, every []Problem) *EvidenceCheck {
	check := &EvidenceCheck{Receipt: receipt}
	check.take(every)
	return check
}

// take counts every problem, lists the capped pick, and keeps the whole list.
func (c *EvidenceCheck) take(every []Problem) {
	c.Problems, c.Truncated = core.ListProblems(every)
	c.Errors = countErrors(every)
	c.every = every
}

// Demote returns a copy with every problem match picks lowered to a warning.
// A fresh check recounts and relists all it found, so an error the cap left out
// is still counted and takes the place a demoted one gives up. A check decoded
// from JSON, or built as a literal, carries only the listed problems, so it
// settles against its totals: only a listed error comes off the count, and the
// ones the cap left out stay counted. Recounting its list instead would drop
// them, which is how an error stops deciding the outcome.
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

// demoted copies problems with every one match picks lowered to a warning, and
// counts the errors among those.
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

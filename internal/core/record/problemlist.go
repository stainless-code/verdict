package recordcore

import (
	"slices"

	"github.com/stainless-code/verdict/internal/core"
)

// The order a full list gives out its places in, first to last.
const (
	listFirstError = iota
	listBlockingError
	listOtherError
	listWarning
	listRanks
)

// listProblems picks the problems a capped list shows and counts the rest. The
// cap bounds what is shown and nothing else: every count and decision reads the
// list it was given. The picks keep their order, so a list within the cap comes
// back unchanged. Past the cap a warning takes only a place no error wants. The
// first error keeps its place because a decision's reason names it, and the
// errors that make evidence insufficient come ahead of unmet spec rows, which
// are verdicts the agent has nothing to repair on.
func listProblems(all []Problem) (listed []Problem, omitted int) {
	if len(all) <= problemCap {
		return slices.Clone(all), 0
	}
	first := slices.IndexFunc(all, func(p Problem) bool { return p.Level == core.ProblemLevelError })
	var ranked [listRanks][]int
	for i := range all {
		rank := listRank(&all[i], i == first)
		ranked[rank] = append(ranked[rank], i)
	}
	picked := slices.Concat(ranked[:]...)[:problemCap]
	slices.Sort(picked)
	listed = make([]Problem, len(picked))
	for i, at := range picked {
		listed[i] = all[at]
	}
	return listed, len(all) - len(listed)
}

// listRank is the rank one problem claims a place with.
func listRank(p *Problem, first bool) int {
	switch {
	case first:
		return listFirstError
	case blocksEvidence(p):
		return listBlockingError
	case p.Level == core.ProblemLevelError:
		return listOtherError
	default:
		return listWarning
	}
}

// blocksEvidence reports whether one problem makes the evidence insufficient:
// an error other than an `unmet` spec row. That row verified, and it withholds
// approval through the spec-failure list the way a `violated` row does, so
// reading it as insufficient would tell the operator the review could not be
// verified, which is the opposite of what the row says.
func blocksEvidence(p *Problem) bool {
	return p.Level == core.ProblemLevelError && p.Code != core.ProblemCodeSpecCheckUnmet
}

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
	c.Problems, c.Truncated = listProblems(every)
	c.Errors = countErrors(every)
	c.every = every
}

// Demote returns a copy with every problem match picks lowered to a warning,
// recounted and relisted over all of them: an error the cap left out is still
// counted, and takes the place a demoted one gives up.
func (c *EvidenceCheck) Demote(match func(*Problem) bool) *EvidenceCheck {
	every := c.every
	if every == nil {
		every = c.Problems
	}
	lowered := slices.Clone(every)
	for i := range lowered {
		if match(&lowered[i]) {
			lowered[i].Level = core.ProblemLevelWarning
		}
	}
	next := *c
	next.take(lowered)
	return &next
}

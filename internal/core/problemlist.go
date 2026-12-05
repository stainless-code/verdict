package core

import "slices"

// ProblemCap bounds the problem list while preserving its full count.
const ProblemCap = 50

// The order a full list gives out its places in, first to last.
const (
	listFirstError = iota
	listBlockingError
	listOtherError
	listWarning
	listRanks
)

// ListProblems picks the problems a capped list shows and counts the rest. The
// cap bounds what is shown and nothing else: every count and decision reads the
// list it was given. The picks keep their order, so a list within the cap comes
// back unchanged. Past the cap a warning takes only a place no error wants. The
// first error keeps its place because a decision's reason names it, and the
// errors that make evidence insufficient come ahead of unmet spec rows, which
// are verdicts the agent has nothing to repair on.
func ListProblems(all []Problem) (listed []Problem, omitted int) {
	if len(all) <= ProblemCap {
		return slices.Clone(all), 0
	}
	first := slices.IndexFunc(all, func(p Problem) bool { return p.Level == ProblemLevelError })
	var ranked [listRanks][]int
	for i := range all {
		rank := listRank(&all[i], i == first)
		ranked[rank] = append(ranked[rank], i)
	}
	picked := slices.Concat(ranked[:]...)[:ProblemCap]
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
	case p.BlocksEvidence():
		return listBlockingError
	case p.Level == ProblemLevelError:
		return listOtherError
	default:
		return listWarning
	}
}

// BlocksEvidence reports whether one problem makes the evidence insufficient:
// an error other than an `unmet` spec row. That row verified, and it withholds
// approval through the spec-failure list the way a `violated` row does, so
// reading it as insufficient would tell the operator the review could not be
// verified, which is the opposite of what the row says.
func (p *Problem) BlocksEvidence() bool {
	return p.Level == ProblemLevelError && p.Code != ProblemCodeSpecCheckUnmet
}

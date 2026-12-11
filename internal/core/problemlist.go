package core

import "slices"

// ProblemCap bounds the problem list while preserving its full count.
const ProblemCap = 50

const (
	listFirstError = iota
	listBlockingError
	listOtherError
	listWarning
	listRanks
)

// ListProblems picks the problems a capped list shows and counts the rest. The
// picks keep their order, so a list within the cap comes back unchanged.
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

// BlocksEvidence reports whether one problem makes the evidence insufficient.
func (p *Problem) BlocksEvidence() bool {
	return p.Level == ProblemLevelError && p.Code != ProblemCodeSpecCheckUnmet
}

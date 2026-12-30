package reportcore

import (
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// passNotes names what a pass rests on beside the review itself.
func passNotes(st *state) string {
	threshold := core.TierRank(st.flags.Check)
	return noted(st, "reported again after it was closed", func(e any) bool { return decidedInTier(e, threshold).ReportedAgain != "" }) +
		noted(st, "closed through MCP", func(e any) bool { return decidedInTier(e, threshold).Actor == readcommon.ActorMCP }) +
		noted(st, "lowered by validation", func(e any) bool { return loweredOut(e, threshold) }) +
		noted(st, "rejected by validation", func(e any) bool { return rejectedInTier(e, threshold) })
}

func noted(st *state, says string, holds func(entry any) bool) string {
	var labels []string
	for _, e := range filterCategory(st.entries, st.flags.Category) {
		if holds(e) {
			labels = append(labels, findingLabel(e))
		}
	}
	if len(labels) == 0 {
		return ""
	}
	return "; " + says + ": " + strings.Join(labels, ", ")
}

func severityRank(e any) int { return core.GateRank(readcommon.FieldOf(e, "severity")) }

// decidedInTier is the decision on a closed finding of the tier, or none.
func decidedInTier(e any, threshold int) readcommon.Decision {
	if readcommon.WithheldSource(e) != "" || severityRank(e) > threshold {
		return readcommon.Decision{}
	}
	decision, _ := readcommon.DecisionOf(e)
	return decision
}

// loweredOut reports an open finding that was in the tier before validation.
func loweredOut(e any, threshold int) bool {
	lowered, ok := readcommon.LoweredOf(e)
	return ok && readcommon.WithheldSource(e) == "" && readcommon.StatusOf(e) == readcommon.StatusOpen &&
		core.GateRank(lowered.From) <= threshold && severityRank(e) > threshold
}

func rejectedInTier(e any, threshold int) bool {
	return readcommon.WithheldSource(e) == "validation" && readcommon.StatusOf(e) == readcommon.StatusOpen &&
		severityRank(e) <= threshold
}

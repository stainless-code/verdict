package core

import (
	"slices"

	"github.com/stainless-code/verdict/internal/jq"
)

// TierUntagged is the metrics bucket for absent, null, or unrecognized
// severities.
const TierUntagged = "untagged"

// TierValues lists the three published severities strongest first.
var TierValues = []string{"critical", "important", "informational"}

// ValidTier reports whether s names one of the published severities.
func ValidTier(s string) bool { return slices.Contains(TierValues, s) }

// TierOf reads one entry's severity bucket: its severity when published,
// untagged when absent, null, or unrecognized.
func TierOf(entry any) string {
	if rank := TierRank(entryField(entry, "severity")); rank < len(TierValues) {
		return TierValues[rank]
	}
	return TierUntagged
}

// TierRank orders a raw severity value by its index in TierValues; absent,
// non-string, or unpublished values rank last.
func TierRank(v any) int {
	if s, ok := v.(string); ok {
		if i := slices.Index(TierValues, s); i >= 0 {
			return i
		}
	}
	return len(TierValues)
}

// GateRank is TierRank for a decision about a merge: a finding whose severity
// is absent or unknown counts as important. A reviewer who left it out said
// nothing about the finding being harmless.
func GateRank(v any) int {
	if rank := TierRank(v); rank < len(TierValues) {
		return rank
	}
	return TierRank("important")
}

func entryField(entry any, key string) any {
	m, ok := entry.(*jq.Obj)
	if !ok || m == nil {
		return nil
	}
	v, _ := m.Get(key)
	return v
}

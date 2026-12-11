package core

import "slices"

// The recorded evidence rungs, strongest first.
const (
	RungReproduced = "reproduced"
	RungRan        = "ran"
	RungWalked     = "walked"
	RungPointed    = "pointed"
	RungSaid       = "said"
)

// RungValues lists the five published rungs strongest first.
var RungValues = []string{RungReproduced, RungRan, RungWalked, RungPointed, RungSaid}

// RungOf reads one entry's recorded rung: said when absent, null, or false,
// and "" when the value names no rung.
func RungOf(entry any) string {
	rank := RungRank(entryField(entry, "rigor"))
	if rank < 0 {
		return ""
	}
	return RungValues[rank]
}

// RungRank orders a raw rigor value by its index in RungValues, and returns -1
// for a value no rung names.
func RungRank(v any) int {
	if v == nil || v == false {
		return slices.Index(RungValues, RungSaid)
	}
	if s, ok := v.(string); ok {
		if i := slices.Index(RungValues, s); i >= 0 {
			return i
		}
	}
	return -1
}

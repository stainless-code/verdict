package recordcore

import (
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// A finding without a severity counts as important, also when a closed one is
// weighed against the next report of it.
func TestKeepHigherWeighsAMissingSeverityAsImportant(t *testing.T) {
	for _, tc := range []struct {
		held, now, keeps, raisedTo any
		name                       string
		opens                      bool
	}{
		{name: "informational, then none", held: "informational", opens: true, raisedTo: "important"},
		{name: "important, then none", held: "important", keeps: "important"},
		{name: "critical, then none", held: "critical", keeps: "critical"},
		{name: "none, then important", now: "important", keeps: "important"},
		{name: "none, then informational", now: "informational"},
		{name: "none, then critical", now: "critical", keeps: "critical", opens: true, raisedTo: "critical"},
		{name: "none twice"},
	} {
		m := decided(tc.held)
		keepHigher(&state{now: "T2", headShort: "abc"}, m, jq.NewObj("severity", tc.now))
		history := jq.Elements(readcommon.FieldOf(m, "history"))
		got := []any{
			readcommon.FieldOf(m, "severity"), readcommon.StatusOf(m) == statusOpen,
			readcommon.FieldOf(history[len(history)-1], readcommon.KeyRaisedTo),
		}
		if want := []any{tc.keeps, tc.opens, tc.raisedTo}; !slices.Equal(got, want) {
			t.Errorf("%s: severity, open, raised to are %v, want %v", tc.name, got, want)
		}
	}
}

func decided(severity any) *jq.Obj {
	closed := jq.NewObj("at", "T1", "event", "triaged", "actor", "human", "note", "fine", "status", "wont-fix")
	return jq.NewObj("sig", "aa", "status", "wont-fix", "severity", severity, "history", []any{closed})
}

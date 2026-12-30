package recordcore_test

import (
	"os"
	"reflect"
	"strings"
	"testing"

	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/testkit"
)

// A change without a spec has no points, so what a review says of points of its
// own changes nothing. With a spec, or with a list of sources that cannot be
// read, the same entry counts.
func TestAMadeUpPointChangesNothing(t *testing.T) {
	const (
		violated = `"spec_checks":[{"item":"The line is old","status":"violated","evidence":{"path":"notes.txt","line":2,"quote":"new line"}}],`
		guessed  = `"spec_checks":[{"requirement":"The line is old","met":false,"evidence":"line 2"}],`
	)
	for _, tc := range []madeUpCase{
		{name: "no spec, a no", checks: violated},
		{name: "no spec, another shape", checks: guessed},
		{name: "context that is no spec", context: `[{"source":"notes","role":"context"}]`, checks: violated},
		{name: "a spec", context: `[{"source":"issue-1","role":"spec"}]`, checks: violated, counts: true},
		{name: "a list that cannot be read", context: `[{"source"`, checks: violated, counts: true},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.check(t) })
	}
}

type madeUpCase struct {
	name, context, checks string
	counts                bool
}

func (tc *madeUpCase) check(t *testing.T) {
	t.Helper()
	const ignored = "review.json has spec_checks, but this change has no spec, so they count for nothing"
	plain := recordSaying(t, tc.context, "")
	resp := recordSaying(t, tc.context, tc.checks)
	if got := !reflect.DeepEqual(resp.Data.Approval, plain.Data.Approval); got != tc.counts {
		t.Errorf("the entry changes the approval: %t, want %t (%+v)", got, tc.counts, resp.Data.Approval)
	}
	if got := hasWarning(resp.Warnings, ignored); got == tc.counts {
		t.Errorf("warnings %q", resp.Warnings)
	}
	raw, err := os.ReadFile(".verdict/state/local-vc/record.json")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Contains(string(raw), "The line is old"); got != tc.counts {
		t.Errorf("record.json keeps the entry: %t, want %t", got, tc.counts)
	}
}

func recordSaying(t *testing.T, contextList, checks string) *recordcore.Response {
	t.Helper()
	writeStoreBundle(t, "local-vc", `{"schema_version":"1","summary":"Read all of it.",`+checks+
		`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}],"coverage":[{"file":"notes.txt","ranges":"all"}],"findings":[]}`)
	if contextList != "" {
		testkit.WriteFile(t, ".verdict/state/local-vc/context.json", contextList)
	}
	resp, ref := recordcore.Run(t.Context(), recordRequest(t, &testkit.Collector{}, "local-vc"))
	if ref != nil {
		t.Fatalf("record: %v", ref)
	}
	return resp
}

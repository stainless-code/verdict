package reportcore_test

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
)

const (
	fullCoverage = `"coverage":{"percent":100,"attested":2,"total":2,"files":1,"exempt":0,"gaps":0}`
	earlyStamp   = `"2026-01-01T00:00:00Z"`
	lateStamp    = `"2026-01-02T00:00:00Z"`
)

func runGate(t *testing.T, flags *reportcore.Flags) *reportcore.Response {
	t.Helper()
	req := core.ReadRequest{Runtime: fixedRuntime(), Repo: "acme/app", Pr: "5101"}
	resp, ref := reportcore.Run(t.Context(), &reportcore.Request{ReadRequest: req, Flags: *flags})
	if ref != nil {
		t.Fatal(ref)
	}
	return resp
}

func claimedRisk(level string) string {
	return `"risk":{"level":"` + level + `","rationale":"Read it.","assessed_head":"` + storeHeadSHA + `"}`
}

// Every dimension judges the newest review of the head, and none borrows what
// that review leaves out from an older one.
func TestNoDimensionBorrowsFromAnOlderReview(t *testing.T) {
	old := `{"head":"` + storeHeadSHA + `","posted_at":` + earlyStamp + `,` + passingEvidence() + `,` + fullCoverage + `,` + claimedRisk("low") + `}`
	for _, tc := range []struct {
		name, newer, dim, status string
		flags                    reportcore.Flags
	}{
		{
			name: "coverage", newer: claimedRisk("low"), dim: "coverage", status: "unknown",
			flags: reportcore.Flags{Check: "important", Coverage: "require", Live: "skip"},
		},
		{
			name: "risk", newer: fullCoverage + `,` + claimedRisk("critical"), dim: "risk", status: "fail",
			flags: reportcore.Flags{MaxRisk: "medium", Live: "skip"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t, "[]")
			writeFile(t, ".verdict/state/5101/post.json", old)
			writeFile(t, ".verdict/state/5101/record.json",
				`{"head":"`+storeHeadSHA+`","recorded_at":`+lateStamp+`,`+passingEvidence()+`,`+tc.newer+`}`)
			resp := runGate(t, &tc.flags)
			if got := dimOf(t, resp, tc.dim); got.Status != tc.status || !resp.GateFailed {
				t.Fatalf("%s = %+v gateFailed = %v, want %s", tc.dim, got, resp.GateFailed, tc.status)
			}
		})
	}
}

func TestPointsNobodyCanReadAreNeverMet(t *testing.T) {
	const met = `{"item":"Page numbers start at 1","status":"met","evidence":{"path":"notes.txt","line":1,"quote":"x"}}`
	graded := strings.Replace(passingEvidence(), `"spec":{"total":0,"covered":0`, `"spec":{"total":1,"covered":1`, 1)
	for _, tc := range []struct{ name, points, detail string }{
		{name: "not stored", detail: "the stored review does not hold the points of the issue, an older verdict wrote it"},
		{name: "nobody graded them", points: `,"spec_checks":[]`, detail: "no reviewer graded the points of the issue"},
		{name: "null", points: `,"spec_checks":null`, detail: "the stored review holds points of the issue that cannot be read"},
		{name: "object", points: `,"spec_checks":{}`, detail: "the stored review holds points of the issue that cannot be read"},
		{name: "text", points: `,"spec_checks":"met"`, detail: "the stored review holds points of the issue that cannot be read"},
		{name: "a row of text", points: `,"spec_checks":[` + met + `,"met"]`, detail: "the stored review holds points of the issue that cannot be read"},
		{name: "a row without its point", points: `,"spec_checks":[{"status":"met"}]`, detail: "the stored review holds points of the issue that cannot be read"},
		{name: "a point that is a number", points: `,"spec_checks":[{"item":7,"status":"met"}]`, detail: "the stored review holds points of the issue that cannot be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture(t, "[]")
			writeFile(t, ".verdict/state/5101/record.json",
				`{"head":"`+storeHeadSHA+`","recorded_at":`+lateStamp+`,`+graded+tc.points+`}`)
			resp := runGate(t, &reportcore.Flags{Check: "important", Live: "skip"})
			if got := dimOf(t, resp, "spec"); got.Status != "unknown" || got.Detail != tc.detail {
				t.Fatalf("spec = %+v, want unknown %q", got, tc.detail)
			}
		})
	}
}

// Four of five points are enough for the evidence, but report names the fifth.
func TestReportNamesAPointNobodyGraded(t *testing.T) {
	specCrossBundle(t, false, point("One works", "met"), point("Two works", "met"),
		point("Three works", "met"), point("Four works", "met"))
	writeFile(t, crossStore+"/context.json", `[{"source":"issue-1","role":"spec"}]`)
	writeFile(t, crossStore+"/context.txt", "<<<UNTRUSTED 1\nissue-1\n- One works\n- Two works\n- Three works\n- Four works\n- Five works\n<<<END UNTRUSTED 1\n")
	out := strings.Join(runGate(t, &reportcore.Flags{}).Human, "\n")
	for _, want := range []string{"points of the issue: 4 met, 1 not graded", "  not graded      Five works"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
}

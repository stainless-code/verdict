package reportcore_test

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	gatecli "github.com/stainless-code/verdict/internal/gate"
)

const pointOne = "Page numbers start at 1"

func point(item, status string) core.SpecCheck {
	check := core.SpecCheck{Item: item, Status: status}
	if status == "met" || status == "violated" {
		check.Evidence = core.SpecEvidence{Path: "notes.txt", Line: 1, Quote: "return unsafeValue"}
	}
	return check
}

// specCrossBundle is a two-finder review whose union carries rows.
func specCrossBundle(t *testing.T, partial bool, rows ...core.SpecCheck) {
	t.Helper()
	if partial {
		incompleteBundle(t, "")
	} else {
		crossBundle(t, "")
	}
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	review := strings.TrimSuffix(crossReview, "}") + `,"spec_checks":` + string(raw) + `}`
	writeFile(t, crossStore+"/review.json", review)
	for _, name := range []string{"/launcher.json", "/verification/verdicts.json"} {
		bound, err := os.ReadFile(crossStore + name)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, crossStore+name, strings.ReplaceAll(string(bound), digestOf(crossReview), digestOf(review)))
	}
	record, err := json.Marshal(core.Record{
		SchemaVersion: "1", Status: "pr", Head: storeHeadSHA, SpecChecks: rows,
		Evidence: &core.EvidenceReceipt{
			Head: storeHeadSHA, DiffSHA256: digestOf(crossDiff),
			Receipts: core.EvidenceReceipts{Complete: true}, Spec: core.EvidenceSpec{Min: 80, Met: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, crossStore+"/record.json", string(record))
}

func TestSpecGateNamesAPointTheReviewersCallUnmet(t *testing.T) {
	const other = "The last page is not cut off"
	for _, tc := range []struct {
		name, status, detail string
		rows                 []core.SpecCheck
		count                int
		partial              bool
	}{
		{
			name: "both say violated", status: "fail", count: 1, detail: "violated spec check: " + pointOne,
			rows: []core.SpecCheck{point(pointOne, "violated"), point(other, "met")},
		},
		{
			name: "both say violated with their own evidence", status: "fail", count: 1, detail: "violated spec check: " + pointOne,
			rows: []core.SpecCheck{point(pointOne, "violated"), {Item: "- " + pointOne, Status: "violated", Note: "other words"}},
		},
		{
			name: "violated and unmet", status: "fail", count: 1, detail: "violated spec check: " + pointOne,
			rows: []core.SpecCheck{point(pointOne, "unmet"), point(pointOne, "violated")},
		},
		{
			name: "they disagree", status: "unknown", count: 1,
			detail: "the two reviewers do not agree whether this point is met: " + pointOne,
			rows:   []core.SpecCheck{point(pointOne, "violated"), point("- [ ] "+pointOne, "met")},
		},
		{
			name: "they disagree on two", status: "unknown", count: 2,
			detail: "the two reviewers do not agree whether 2 points are met, the first is: " + pointOne,
			rows: []core.SpecCheck{
				point(pointOne, "violated"), point(other, "met"), point(pointOne, "met"), point(other, "unmet"),
			},
		},
		{
			name: "one agreed, one not", status: "fail", count: 2, detail: "2 failed spec checks: violated spec check: " + other,
			rows: []core.SpecCheck{point(pointOne, "violated"), point(pointOne, "met"), point(other, "violated")},
		},
		{
			name: "numbered points with the same words", status: "fail", count: 1, detail: "violated spec check: 1. " + pointOne,
			rows: []core.SpecCheck{point("1. "+pointOne, "violated"), point("2. "+pointOne, "met")},
		},
		{
			name: "the review stopped halfway", status: "unknown", count: 1, partial: true,
			detail: "a reviewer says this point is not met, but the review did not finish, so nobody confirmed it: " +
				pointOne,
			rows: []core.SpecCheck{point(pointOne, "violated")},
		},
		{
			name: "all met", status: "pass", detail: "no violated spec check",
			rows: []core.SpecCheck{point(pointOne, "met"), point(other, "n/a")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specCrossBundle(t, tc.partial, tc.rows...)
			resp := runCross(t)
			assertSpecDim(t, resp, tc.status, tc.count, tc.detail)
			passes := tc.status == "pass"
			if resp.GateFailed == passes || resp.Data.Approval.Approved != passes {
				t.Errorf("GateFailed = %v, approval = %+v\n%s", resp.GateFailed, resp.Data.Approval, dimSummary(resp))
			}
		})
	}
}

func TestSpecGateSaysWhatAPersonCanDo(t *testing.T) {
	const again = "then fetch, review and record again, then re-run gate"
	for _, tc := range []struct {
		name, want string
		rows       []core.SpecCheck
	}{
		{
			name: "not met", rows: []core.SpecCheck{point(pointOne, "violated")},
			want: "try: change the code so it meets the point, or correct the point in the issue, " + again,
		},
		{
			name: "not agreed", rows: []core.SpecCheck{point(pointOne, "violated"), point(pointOne, "met")},
			want: "try: read the point and the code yourself: if the point is not met, change the code, " +
				"otherwise say it more clearly in the issue, " + again,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specCrossBundle(t, false, tc.rows...)
			var human bytes.Buffer
			r := &cli.Runner{Out: &human, Human: &human, Diag: &bytes.Buffer{}, Now: fixedRuntime().Now}
			code := gatecli.Run(t.Context(), r, []string{"--max-severity", "important", "--live", "skip", "--coverage", "warn"},
				gatecli.Request{Repo: "acme/app", Pr: "5101"})
			lines := strings.Split(strings.TrimSpace(human.String()), "\n")
			if got := lines[len(lines)-1]; code != cli.ExitRefused || got != tc.want {
				t.Fatalf("exit %d, last line %q\nwant exit 1, %q", code, got, tc.want)
			}
		})
	}
}

func TestReportListsThePointsOfTheIssue(t *testing.T) {
	specCrossBundle(t, false, point(pointOne, "violated"), point("The last page is not cut off", "met"),
		point("Sorting stays\nstable", "met"), point("Sorting stays\nstable", "violated"),
		point("Empty lists work", "unmet"), point("Works on Windows", "n/a"))
	req := crossRequest()
	req.Flags = reportcore.Flags{}
	resp, ref := reportcore.Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	want := []string{
		"points of the issue: 1 met, 2 not met, 1 the reviewers do not agree on, 1 does not apply",
		"  not met         " + pointOne,
		"  met             The last page is not cut off",
		"  not agreed      Sorting stays stable",
		"  not met         Empty lists work",
		"  does not apply  Works on Windows",
	}
	start := slices.Index(resp.Human, want[0])
	if start < 0 || start+len(want) > len(resp.Human) || !slices.Equal(resp.Human[start:start+len(want)], want) {
		t.Fatalf("report:\n%s\nwant:\n%s", strings.Join(resp.Human, "\n"), strings.Join(want, "\n"))
	}
}

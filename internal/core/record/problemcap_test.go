package recordcore_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

// noisyFindings renders n informational findings whose quote the diff does not
// carry. Each is one warning-level evidence problem and nothing else, so they
// fill a capped list without deciding anything themselves.
func noisyFindings(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = `{"path":"notes.txt","line":2,"side":"RIGHT","severity":"informational",` +
			`"claim":"Noise ` + strconv.Itoa(i) + `.","quote":"absent from the diff",` +
			`"confidence":"high","rigor":"pointed"}`
	}
	return out
}

// omittedGaps reads the stored receipt's omission count off the record bytes: 0
// when the key is absent.
func omittedGaps(t *testing.T, dir string) int {
	t.Helper()
	var rec struct {
		Evidence struct {
			GapsOmitted int `json:"gaps_omitted"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal([]byte(readStore(t, dir+"/record.json")), &rec); err != nil {
		t.Fatalf("decode record.json: %v", err)
	}
	return rec.Evidence.GapsOmitted
}

// TestRecordNoiseNeverHidesMissingSpecChecks proves warnings cannot buy an
// approval: a review with no spec checklist is withheld for the same reason
// whether nothing, 49, 50, or 500 warnings come before the missing rows, and
// the receipt, the warning, and the body all count what the list leaves out.
func TestRecordNoiseNeverHidesMissingSpecChecks(t *testing.T) {
	for _, tc := range []noiseCase{
		{noise: 0, listed: 2, omitted: 0},
		{noise: 49, listed: 50, omitted: 1, more: "+46 more"},
		{noise: 50, listed: 50, omitted: 2, more: "+47 more"},
		{noise: 500, listed: 50, omitted: 452, more: "+497 more"},
	} {
		t.Run(strconv.Itoa(tc.noise), func(t *testing.T) { assertNoiseWithheld(t, tc) })
	}
}

// noiseCase is how much noise one case adds and what the lists then show.
type noiseCase struct {
	more    string
	noise   int
	listed  int
	omitted int
}

// The two gaps a spec bundle with no checklist carries, in order.
const (
	firstSpecGap  = `spec item 1 ("- the record must verify quotes") has no check`
	secondSpecGap = `spec item 2 ("- the record must receipt every hunk") has no check`
)

// assertNoiseWithheld records one noisy spec review and pins the decision, the
// listed gaps, and every overflow count.
func assertNoiseWithheld(t *testing.T, tc noiseCase) {
	t.Helper()
	dir := specStatusBundle(t, evidenceReview(noisyFindings(tc.noise), receiptFragment))
	resp, ref := recordEvidence(t, false)
	if ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
	assertSpecWithheld(t, dir, evidenceOf(t, resp))
	if ev := evidenceOf(t, resp); len(ev.Gaps) != tc.listed || ev.Gaps[0] != firstSpecGap || ev.Gaps[1] != secondSpecGap {
		t.Errorf("gaps = %d %q, want %d led by both spec errors", len(ev.Gaps), ev.Gaps, tc.listed)
	}
	if got := omittedGaps(t, dir); got != tc.omitted {
		t.Errorf("gaps_omitted = %d, want %d", got, tc.omitted)
	}
	assertMoreGaps(t, resp, tc.more)
}

// assertSpecWithheld proves the missing checklist makes the evidence
// insufficient and withholds the stored approval for the first missing row.
func assertSpecWithheld(t *testing.T, dir string, ev *core.EvidenceReceipt) {
	t.Helper()
	if want := (core.EvidenceSpec{Total: 2, Min: 80}); !ev.Insufficient || ev.Spec != want {
		t.Errorf("insufficient = %v, spec = %+v, want insufficient with %+v", ev.Insufficient, ev.Spec, want)
	}
	approval := requireApproval(t, storedRecord(t, dir), false, true)
	if want := "review-insufficient: " + firstSpecGap; approval.Reason != want {
		t.Errorf("reason = %q, want %q", approval.Reason, want)
	}
}

// assertMoreGaps pins the overflow count record's warning and the rendered body
// carry; an empty want means neither may claim an overflow.
func assertMoreGaps(t *testing.T, resp *recordcore.Response, want string) {
	t.Helper()
	warnings := strings.Join(evidenceLines(resp.Warnings), "\n")
	if want == "" {
		if strings.Contains(warnings, "more gap(s)") || strings.Contains(resp.Body, "more — see record.json") {
			t.Errorf("a complete list claims an overflow:\n%s\n%s", warnings, resp.Body)
		}
		return
	}
	if line := "evidence: " + want + " gap(s) — see record.json evidence.gaps"; !strings.Contains(warnings, line) {
		t.Errorf("warnings = %q, want %q", warnings, line)
	}
	if line := "(" + want + " — see record.json)"; !strings.Contains(resp.Body, line) {
		t.Errorf("body lacks %q:\n%s", line, resp.Body)
	}
}

// TestCheckNoiseNeverHidesALaterError proves the check counts and lists an
// error that follows any number of warnings, and says how many it left out.
func TestCheckNoiseNeverHidesALaterError(t *testing.T) {
	for _, tc := range []noiseCase{
		{noise: 0, listed: 1}, {noise: 50, listed: 50, omitted: 1}, {noise: 500, listed: 50, omitted: 451},
	} {
		t.Run(strconv.Itoa(tc.noise), func(t *testing.T) { assertReceiptGapCounted(t, tc) })
	}
}

// assertReceiptGapCounted checks one noisy review that receipts nothing and
// pins the count, the list, and the overflow around its one error.
func assertReceiptGapCounted(t *testing.T, tc noiseCase) {
	t.Helper()
	res := checkEvidence(t, evidenceReview(noisyFindings(tc.noise), ""), nil)
	if res.Errors != 1 || res.Evidence.Errors != 1 || !res.Evidence.Receipt.Insufficient {
		t.Errorf("errors = %d, evidence = %d, insufficient = %v, want 1, 1, true",
			res.Errors, res.Evidence.Errors, res.Evidence.Receipt.Insufficient)
	}
	assertListed(t, res.Evidence.Problems, tc.listed, "$.receipts", core.ProblemCodeReceiptMissing)
	if got := wireEvidenceTruncated(t, res); got != tc.omitted {
		t.Errorf("evidence.problems_truncated = %d, want %d", got, tc.omitted)
	}
}

// checkEvidence writes the fixture bundle around review and runs the shared
// bundle check over it.
func checkEvidence(t *testing.T, review string, files map[string]string) recordcore.CheckResult {
	t.Helper()
	res, ref := recordcore.CheckBundle(evidenceBundle(t, review, files), []byte(review))
	if ref != nil {
		t.Fatalf("CheckBundle refusal: %v", ref)
	}
	return res
}

// wireEvidenceTruncated reads the evidence overflow off the check's JSON, the
// form a round keeps on disk.
func wireEvidenceTruncated(t *testing.T, res recordcore.CheckResult) int {
	t.Helper()
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Evidence struct {
			Truncated int `json:"problems_truncated"`
		} `json:"evidence"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	return wire.Evidence.Truncated
}

// assertListed proves a capped list holds want entries and still carries the
// error at path.
func assertListed(t *testing.T, problems []recordcore.Problem, want int, path, code string) {
	t.Helper()
	if len(problems) != want {
		t.Errorf("listed = %d, want %d", len(problems), want)
	}
	if !slices.ContainsFunc(problems, func(p recordcore.Problem) bool {
		return p.Path == path && p.Code == code && p.Level == core.ProblemLevelError
	}) {
		t.Errorf("the error %s at %s is not listed: %+v", code, path, problems)
	}
}

// TestUnmetRowsNeverHideAMissingCheck proves unmet rows, which are errors that
// leave the evidence sufficient, cannot push out the error that does not: the
// item nobody checked still decides, and the reason still names the first gap.
func TestUnmetRowsNeverHideAMissingCheck(t *testing.T) {
	var bullets strings.Builder
	rows := make([]string, 60)
	for i := range 61 {
		item := "- requirement " + strconv.Itoa(i+1)
		bullets.WriteString(item + "\n")
		if i < len(rows) {
			rows[i] = `{"item":"` + item + `","status":"unmet","note":"not built"}`
		}
	}
	res := checkEvidence(t, evidenceReview(nil, receiptFragment+specChecks(rows...)), map[string]string{
		"context.txt": "<<<UNTRUSTED nonce=abc123 source=context>>>\nSPEC.md\n" + bullets.String() +
			"<<<END UNTRUSTED nonce=abc123>>>\n",
		"context.json": specManifest("SPEC.md", "spec"),
	})
	if res.Evidence.Errors != 61 || !res.Evidence.Receipt.Insufficient {
		t.Errorf("errors = %d, insufficient = %v, want 61 and true", res.Evidence.Errors, res.Evidence.Receipt.Insufficient)
	}
	assertListed(t, res.Evidence.Problems, 50, "$.spec_checks", core.ProblemCodeSpecCheckMissing)
	wantFirst := core.SpecCheckUnmetProblem(0, "- requirement 1").Message
	if got := res.Evidence.Receipt.Gaps[0]; got != wantFirst {
		t.Errorf("first gap = %q, want the first error %q", got, wantFirst)
	}
}

// TestShapeWarningsNeverHideAShapeError proves the shape checker lists an error
// that follows more warnings than the cap, whether the warnings are its own or
// the normalizer's repairs, so the refusal names what refused.
func TestShapeWarningsNeverHideAShapeError(t *testing.T) {
	var unknown strings.Builder
	for i := range 60 {
		unknown.WriteString(`"extra` + strconv.Itoa(i) + `":1,`)
	}
	var aliased []string
	for _, finding := range noisyFindings(60) {
		aliased = append(aliased, strings.Replace(finding, `"path"`, `"file"`, 1))
	}
	noisy := strings.Replace(noisyFindings(1)[0], `{`, `{`+unknown.String(), 1)
	broken := `{"path":"elsewhere.txt","line":2,"side":"RIGHT","severity":"informational",` +
		`"claim":"Outside the diff.","quote":"x","confidence":"high","rigor":"pointed"}`
	for name, findings := range map[string][]string{
		"checker warnings": {noisy, broken},
		"repairs":          append(aliased, broken),
	} {
		t.Run(name, func(t *testing.T) {
			res := checkEvidence(t, evidenceReview(findings, receiptFragment), nil)
			assertShapeErrorListed(t, res, "$.findings["+strconv.Itoa(len(findings)-1)+"].path")
		})
	}
}

// assertShapeErrorListed proves the one shape error at path survives a capped
// list into the refusal, and the overflow counts everything else left out.
func assertShapeErrorListed(t *testing.T, res recordcore.CheckResult, path string) {
	t.Helper()
	if res.ShapeErrors() != 1 || res.Warnings < 60 {
		t.Fatalf("shape errors = %d, warnings = %d, want 1 and at least 60", res.ShapeErrors(), res.Warnings)
	}
	if want := res.ShapeErrors() + res.Warnings - len(res.Problems); res.Truncated != want {
		t.Errorf("truncated = %d, want %d", res.Truncated, want)
	}
	refusal := recordcore.ReviewRefusal(res, false)
	if refusal == nil {
		t.Fatal("refusal = nil, want bad-review-input")
	}
	assertListed(t, refusal.Problems, 50, path, core.ProblemCodePathNotInDiff)
}

package run

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

// noisyDoc is a review with n informational findings whose quote the diff does
// not carry — n warnings — and tail as its remaining top-level keys.
func noisyDoc(summary string, n int, tail string) string {
	findings := make([]string, n)
	for i := range findings {
		findings[i] = `{"path":"notes.txt","line":2,"side":"RIGHT","claim":"noise ` + strconv.Itoa(i) + `",` +
			`"quote":"gone","severity":"informational","confidence":"high","rigor":"walked"}`
	}
	return `{"schema_version":"1","summary":"> ✅ ` + summary + ` Review text here.",` + tail +
		`"findings":[` + strings.Join(findings, ",") + `]}`
}

// TestRepairOneShotNoiseNeverHidesAReceiptGap proves a one-shot run refuses a
// review that receipts nothing however many warnings come before the gap.
func TestRepairOneShotNoiseNeverHidesAReceiptGap(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ noise, omitted int }{
		{noise: 0}, {noise: 49}, {noise: 50, omitted: 1}, {noise: 500, omitted: 451},
	} {
		t.Run(strconv.Itoa(tc.noise), func(t *testing.T) {
			t.Parallel()
			assertReceiptGapRefused(t, tc.noise, tc.omitted)
		})
	}
}

// assertReceiptGapRefused runs one one-shot round over an unreceipted review
// with noise warnings and pins the refusal's count, list, and overflow.
func assertReceiptGapRefused(t *testing.T, noise, omitted int) {
	t.Helper()
	root := repairFixture(t)
	cmdr := perCall(t, root, noisyDoc("noise", noise, ""))
	_, ref := Run(t.Context(), repairRequest(root, cmdr, "1", &collector{}))
	if ref == nil || ref.Code != core.CodeReviewInsufficient {
		t.Fatalf("ref = %v, want review-insufficient", ref)
	}
	if !strings.HasPrefix(ref.Message, "1 evidence error(s): hunk ") {
		t.Errorf("message = %q, want the one receipt error counted and named", ref.Message)
	}
	if !hasProblemIn(ref, "$.receipts", core.ProblemCodeReceiptMissing) || ref.ProblemsTruncated != omitted {
		t.Errorf("truncated = %d, problems = %+v, want the receipt gap listed and %d omitted",
			ref.ProblemsTruncated, ref.Problems, omitted)
	}
}

// TestRepairRoundsCountEveryProblem proves the loop's own counts come from
// every problem: the re-prompt and the attempt report all of them although the
// list holds 50.
func TestRepairRoundsCountEveryProblem(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	dir := bundleDir(root)
	cmdr := perCall(t, root, noisyDoc("first", 500, ""), noisyDoc("second", 500, ""))
	_, ref := Run(t.Context(), repairRequest(root, cmdr, "2", &collector{}))
	if ref == nil || ref.Code != core.CodeReviewInsufficient {
		t.Fatalf("ref = %v, want review-insufficient", ref)
	}
	assertSpawns(t, cmdr, 2)
	const counts = "the review.json above has 1 error(s) and 500 warning(s)."
	if prompt := lastPrompt(cmdr, 2); !strings.Contains(prompt, counts) ||
		!strings.Contains(prompt, `"code":"receipt-missing"`) {
		t.Errorf("round-2 prompt lacks %q or the receipt gap:\n%s", counts, prompt)
	}
	assertCappedAttempt(t, recordedAttempt(t, dir, 2))
}

// assertCappedAttempt pins the attempt the launcher kept: the listed problems
// led by the one error, and the overflow behind them.
func assertCappedAttempt(t *testing.T, attempt map[string]any) {
	t.Helper()
	problems, ok := attempt["problems"].([]any)
	if !ok || len(problems) != 50 || asMap(t, problems[0])["code"] != core.ProblemCodeReceiptMissing {
		t.Errorf("attempt problems = %d, want 50 led by the receipt gap", len(problems))
	}
	if got := fmt.Sprint(attempt["truncated"]); got != "451" {
		t.Errorf("attempt truncated = %v, want 451", got)
	}
}

// TestRepairShapeWarningsNeverTurnAShapeErrorIntoCoverage proves a shape
// error behind more warnings than the cap keeps its own refusal under
// --require-coverage: a finder's review survives a coverage-only verdict.
func TestRepairShapeWarningsNeverTurnAShapeErrorIntoCoverage(t *testing.T) {
	t.Parallel()
	var unknown strings.Builder
	for i := range 60 {
		unknown.WriteString(`"extra` + strconv.Itoa(i) + `":1,`)
	}
	finding := `{"path":"notes.txt","line":2,"side":"RIGHT","claim":"note","quote":"new",` +
		`"severity":"informational","confidence":"high","rigor":"walked"}`
	broken := strings.Replace(finding, "notes.txt", "elsewhere.txt", 1)
	doc := `{"schema_version":"1","summary":"> ✅ shape Review text here.",` + receiptDoc + `,"findings":[` +
		strings.Replace(finding, "{", "{"+unknown.String(), 1) + "," + broken + `]}`
	root := repairFixture(t)
	_, ref := Run(t.Context(), coverageRequest(root, perCall(t, root, doc), "1"))
	if ref == nil || ref.Code != recordcore.CodeBadReviewInput {
		t.Fatalf("ref = %v, want bad-review-input", ref)
	}
	if !hasProblemIn(ref, "$.findings[1].path", core.ProblemCodePathNotInDiff) {
		t.Errorf("problems = %+v, want the shape error listed", ref.Problems)
	}
}

// TestCoverageRefusalCountsEveryError proves the coverage verdict reads the
// error count, not the list: an error the list does not show still means the
// gap is not the only one left.
func TestCoverageRefusalCountsEveryError(t *testing.T) {
	t.Parallel()
	listed := []core.Problem{{
		Path: "$.coverage", Code: core.ProblemCodeCoverageIncomplete, Level: core.ProblemLevelError, Message: msgNoCoverage,
	}}
	if ref := coverageRefusal(recordcore.CheckResult{Problems: listed, Errors: 2}, ""); ref != nil {
		t.Errorf("ref = %v, want nil: a second error is counted", ref)
	}
	if ref := coverageRefusal(recordcore.CheckResult{Problems: listed, Errors: 1}, ""); ref == nil {
		t.Error("ref = nil, want coverage-incomplete for the only error")
	}
}

// manyUnmetSpec writes a spec bundle of n requirements and returns a review
// that grades every one `unmet`: n errors the receipt calls sufficient.
func manyUnmetSpec(t *testing.T, dir string, n int) string {
	t.Helper()
	var bullets strings.Builder
	rows := make([]string, n)
	for i := range rows {
		item := "- requirement " + strconv.Itoa(i+1)
		bullets.WriteString(item + "\n")
		rows[i] = `{"item":"` + item + `","status":"unmet","note":"not built"}`
	}
	specContext(t, dir)
	fenced := "<<<UNTRUSTED nonce=abc123 source=context>>>\nSPEC.md\n" + bullets.String() +
		"<<<END UNTRUSTED nonce=abc123>>>\n"
	if err := os.WriteFile(filepath.Join(dir, "context.txt"), []byte(fenced), 0o644); err != nil {
		t.Fatal(err)
	}
	return `{"schema_version":"1","summary":"> ✅ unmet Review text here.","findings":[],` +
		`"spec_checks":[` + strings.Join(rows, ",") + `]}`
}

// TestRepairHandOffCountsEveryUnmetRow proves the hand-off warning counts the
// rows past the ones it names from every error, the ones the capped list left
// out included.
func TestRepairHandOffCountsEveryUnmetRow(t *testing.T) {
	t.Parallel()
	root := repairFixture(t)
	doc := manyUnmetSpec(t, bundleDir(root), 61)
	var lines collector
	_, ref := Run(t.Context(), repairRequest(root, perCall(t, root, doc, doc), "2", &lines))
	requireRun(t, ref)
	const tail = `$.spec_checks[2].status: spec check 2 ("- requirement 3") is unmet; +58 more` +
		" — record records the review and withholds approval"
	if len(lines.warns) != 1 || !strings.HasSuffix(lines.warns[0], tail) {
		t.Errorf("warnings = %q, want one ending %q", lines.warns, tail)
	}
}

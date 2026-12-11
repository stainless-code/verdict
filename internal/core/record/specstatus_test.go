package recordcore_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

func specStatusReview(fragment string) string {
	return evidenceReview(nil, receiptFragment+fragment)
}

func specChecks(rows ...string) string {
	return `"spec_checks":[` + strings.Join(rows, ",") + `],`
}

const metRow = `{"item":"- the record must verify quotes","status":"met",` +
	`"evidence":{"path":"notes.txt","line":2,"quote":"new line"}}`

const unmetRow = `{"item":"- the record must receipt every hunk","status":"unmet",` +
	`"note":"nothing receipts hunks yet"}`

func specStatusBundle(t *testing.T, review string) string {
	t.Helper()
	return evidenceBundle(t, review, map[string]string{
		"context.txt":  specContext("SPEC.md"),
		"context.json": specManifest("SPEC.md", "spec"),
	})
}

func checkSpec(t *testing.T, review string) recordcore.CheckResult {
	t.Helper()
	dir := specStatusBundle(t, review)
	res, ref := recordcore.CheckBundle(dir, []byte(review))
	if ref != nil {
		t.Fatalf("CheckBundle refusal: %v", ref)
	}
	return res
}

func specCheckProblems(res recordcore.CheckResult) []recordcore.Problem {
	all := res.Problems
	if res.Evidence != nil {
		all = append(slices.Clone(all), res.Evidence.Problems...)
	}
	var out []recordcore.Problem
	for _, p := range all {
		if strings.HasPrefix(p.Path, "$.spec_checks") {
			out = append(out, p)
		}
	}
	return out
}

func assertSpecProblem(t *testing.T, res recordcore.CheckResult, path, code, level string) recordcore.Problem {
	t.Helper()
	for _, p := range specCheckProblems(res) {
		if p.Path == path && p.Code == code && p.Level == level {
			return p
		}
	}
	t.Fatalf("problems = %+v, want %s %s at %s", specCheckProblems(res), level, code, path)
	return recordcore.Problem{}
}

func TestRecordUnmetSpecCheckWithholdsApproval(t *testing.T) {
	dir := specStatusBundle(t, specStatusReview(specChecks(metRow, unmetRow)))
	resp, ref := recordEvidence(t, false)
	if ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
	ev := evidenceOf(t, resp)
	if ev.Insufficient {
		t.Errorf("evidence = %+v, want sufficient: an unmet row verified", ev)
	}
	if want := (core.EvidenceSpec{Total: 2, Covered: 2, Min: 80, Met: true}); ev.Spec != want {
		t.Errorf("spec = %+v, want %+v", ev.Spec, want)
	}
	approval := storedRecord(t, dir).Approval
	if approval == nil || approval.Approved {
		t.Fatalf("approval = %+v, want withheld", approval)
	}
	const wantReason = "unmet spec check: - the record must receipt every hunk"
	if approval.Reason != wantReason {
		t.Errorf("reason = %q, want %q", approval.Reason, wantReason)
	}
}

func TestUnmetSpecCheckNamesTheItemAndCarriesNoNote(t *testing.T) {
	res := checkSpec(t, specStatusReview(specChecks(metRow, unmetRow)))
	p := assertSpecProblem(t, res, "$.spec_checks[1].status", core.ProblemCodeSpecCheckUnmet, core.ProblemLevelError)
	if !strings.Contains(p.Message, "- the record must receipt every hunk") {
		t.Errorf("message = %q, want the item text", p.Message)
	}
	if strings.Contains(p.Message, "nothing receipts hunks yet") {
		t.Errorf("message = %q, want the note kept out of it", p.Message)
	}
}

func TestUnmetSpecCheckNeedsNote(t *testing.T) {
	noNote := `{"item":"- the record must receipt every hunk","status":"unmet"}`
	res := checkSpec(t, specStatusReview(specChecks(metRow, noNote)))
	assertSpecProblem(t, res, "$.spec_checks[1].note", core.ProblemCodeSpecNoteMissing, core.ProblemLevelError)
	if ref := recordcore.ReviewRefusal(res, false); ref == nil || ref.Code != recordcore.CodeBadReviewInput {
		t.Fatalf("refusal = %+v, want bad-review-input", ref)
	}
}

func TestNASpecCheckWithoutNoteWarnsUntilStrict(t *testing.T) {
	na := `{"item":"- the record must receipt every hunk","status":"n/a"}`
	res := checkSpec(t, specStatusReview(specChecks(metRow, na)))
	assertSpecProblem(t, res, "$.spec_checks[1].note", core.ProblemCodeSpecNAUnjustified, core.ProblemLevelWarning)
	if ref := recordcore.ReviewRefusal(res, false); ref != nil {
		t.Fatalf("default refusal: %v, want the unexplained n/a recorded", ref)
	}
	strict := recordcore.ReviewRefusal(res, true)
	if strict == nil || strict.Code != recordcore.CodeBadReviewInput {
		t.Fatalf("strict refusal = %+v, want bad-review-input", strict)
	}
	if !slices.ContainsFunc(strict.Problems, func(p core.Problem) bool {
		return p.Code == core.ProblemCodeSpecNAUnjustified && p.Level == core.ProblemLevelError
	}) {
		t.Errorf("strict problems = %+v, want the n/a warning promoted", strict.Problems)
	}
}

func TestNASpecCheckWithNoteRecords(t *testing.T) {
	na := `{"item":"- the record must receipt every hunk","status":"n/a",` +
		`"note":"this change adds no hunk receipts"}`
	res := checkSpec(t, specStatusReview(specChecks(metRow, na)))
	if got := specCheckProblems(res); len(got) != 0 {
		t.Fatalf("problems = %+v, want none", got)
	}
	if _, ref := recordEvidence(t, false); ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
}

func TestUnmetSpecCheckRefusesEvidence(t *testing.T) {
	withEvidence := `{"item":"- the record must receipt every hunk","status":"unmet",` +
		`"note":"nothing receipts hunks yet",` +
		`"evidence":{"path":"notes.txt","line":2,"quote":"new line"}}`
	res := checkSpec(t, specStatusReview(specChecks(metRow, withEvidence)))
	p := assertSpecProblem(t, res, "$.spec_checks[1].evidence.path", core.ProblemCodeSpecEvidenceMismatch, core.ProblemLevelError)
	if !strings.Contains(p.Message, "has no diff line to quote") {
		t.Errorf("message = %q, want the reason the evidence is refused", p.Message)
	}
}

func TestSpecNoteBounds(t *testing.T) {
	cases := []struct {
		name  string
		note  string
		code  string
		level string
	}{
		{"non-string", `false`, core.ProblemCodeWrongType, core.ProblemLevelError},
		{"blank", `"   "`, core.ProblemCodeOutOfRange, core.ProblemLevelError},
		{"too long", `"` + strings.Repeat("x", 501) + `"`, core.ProblemCodeOutOfRange, core.ProblemLevelError},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			row := `{"item":"- the record must receipt every hunk","status":"unmet","note":` + c.note + `}`
			res := checkSpec(t, specStatusReview(specChecks(metRow, row)))
			assertSpecProblem(t, res, "$.spec_checks[1].note", c.code, c.level)
		})
	}
}

func TestSpecAbsentBundleOwesNoChecks(t *testing.T) {
	review := evidenceReview(nil, receiptFragment+specChecks())
	dir := evidenceBundle(t, review, map[string]string{
		"context.txt":  specContext("NOTES.md"),
		"context.json": specManifest("NOTES.md", "context"),
	})
	resp, ref := recordEvidence(t, false)
	if ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
	if ev := evidenceOf(t, resp); ev.Spec != (core.EvidenceSpec{Met: true}) {
		t.Errorf("spec = %+v, want no checklist", ev.Spec)
	}
	if approval := storedRecord(t, dir).Approval; approval == nil || !approval.Approved {
		t.Errorf("approval = %+v, want approved: nothing asked for a checklist", approval)
	}
}

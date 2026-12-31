package reportcore

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestAnUnfinishedReviewAttestsNothing(t *testing.T) {
	env := compareFixture(t)
	local := ".verdict/state/local-head"
	for name, body := range map[string]string{
		"source.json": `{"repo":"acme/app","head_sha":"` + compareHeadSHA + `"}`, "findings.json": compareTargetFindings,
		"full.diff": compareFullDiff, "review.json": compareReview, "excluded.json": compareExcluded,
	} {
		writeCompareFile(t, local+"/"+name, body)
	}
	if err := readcommon.WriteUnfinished(local, &readcommon.Unfinished{Agent: "claude", Code: "agent-failed", Reason: "claude exited 1"}); err != nil {
		t.Fatal(err)
	}
	resp, ref := Run(context.Background(), &Request{
		Runtime: &core.Runtime{Now: func() time.Time { return compareNow }}, Repo: "acme/app", Pr: "local-head",
		Flags: Flags{Compare: env.baseline}, Effective: core.Defaults(),
	})
	if ref != nil {
		t.Fatal(ref)
	}
	if n := resp.Data.Compare.Counts.Resolved; n != 0 {
		t.Errorf("resolved = %d, want nothing resolved by a review that did not finish", n)
	}
	if said := strings.Join(resp.Warnings, "\n"); !strings.Contains(said, "the latest review did not finish") || !strings.Contains(said, "claude exited 1") {
		t.Errorf("warnings = %q, want why the latest review is missing", resp.Warnings)
	}
}

func TestGateNamesTheUnfinishedReviewWithNothingRecorded(t *testing.T) {
	t.Chdir(t.TempDir())
	writeCompareFile(t, ".verdict/state/local-head/source.json", `{"repo":"acme/app","head_sha":"`+compareHeadSHA+`"}`)
	if err := readcommon.WriteUnfinished(".verdict/state/local-head", &readcommon.Unfinished{
		Agent: "claude", Code: "agent-failed", Reason: "claude exited 1",
	}); err != nil {
		t.Fatal(err)
	}
	_, ref := Run(context.Background(), &Request{
		Runtime: &core.Runtime{Now: func() time.Time { return compareNow }}, Repo: "acme/app", Pr: "local-head",
		Flags: Flags{Check: "important", Live: "skip"}, Effective: core.Defaults(),
	})
	if ref == nil || ref.Code != readcommon.CodeMissingFindings || !strings.Contains(ref.Message, "the reviewer did not finish: claude exited 1") {
		t.Errorf("gate = %v, want missing-findings that names the unfinished review", ref)
	}
}

func TestGateNamesTwoReviewersThatFailedWithNothingRecorded(t *testing.T) {
	t.Chdir(t.TempDir())
	const dir = ".verdict/state/local-head/"
	writeCompareFile(t, dir+"source.json", `{"repo":"acme/app","head_sha":"`+compareHeadSHA+`"}`)
	writeCompareFile(t, dir+"run.json", `{"execution":{"id":"a1","finders":2}}`)
	writeCompareFile(t, dir+"launcher.json", `{"execution_id":"a1","status":"in-progress","failures":[{"phase":"x-finder-1","code":"agent-failed"}]}`)
	_, ref := Run(context.Background(), &Request{
		Runtime: &core.Runtime{Now: func() time.Time { return compareNow }}, Repo: "acme/app", Pr: "local-head",
		Flags: Flags{Check: "important", Live: "skip"}, Effective: core.Defaults(),
	})
	if ref == nil || ref.Code != readcommon.CodeMissingFindings || !strings.Contains(ref.Message, "x-finder-1 agent-failed") ||
		!strings.Contains(core.RefusalHint(ref), "'verdict run'") {
		t.Errorf("gate = %v, want missing-findings that names the run and the way on", ref)
	}
}

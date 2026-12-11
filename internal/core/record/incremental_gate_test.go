package recordcore_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/testkit"
)

const incrementalFullDiff = "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n" +
	"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n" +
	"diff --git a/delta.txt b/delta.txt\nindex 3333333..4444444 100644\n" +
	"--- a/delta.txt\n+++ b/delta.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

const incrementalDeltaDiff = "diff --git a/delta.txt b/delta.txt\n" +
	"@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

const incrementalPrior = `[{"file":"notes.txt","ranges":"1-3"}]`

func incrementalReview(extra string) string {
	return `{"schema_version":"1","body":"> [!IMPORTANT]\n> Incremental gate fixture body with enough length.","approved":false,` +
		extra + `"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"},` +
		`{"hunk":"delta.txt\tNEW\t1\t3","quote":"new line"}],` +
		`"comments":[{"path":"delta.txt","line":2,"side":"RIGHT",` +
		`"body":"Cited finding here with enough substance.","rigor":"walked","severity":"important"}]}`
}

func incrementalBundle(t *testing.T, review, prior string) {
	t.Helper()
	t.Chdir(t.TempDir())
	dir := ".verdict/state/" + coverageSlug
	testkit.WriteFile(t, dir+"/source.json", `{"head_sha":"`+coverageHead+
		`","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_ref":"work"}`)
	testkit.WriteFile(t, dir+"/full.diff", incrementalFullDiff)
	testkit.WriteFile(t, dir+"/hunks.tsv", hunks.Format(hunks.Parse(incrementalFullDiff)))
	testkit.WriteFile(t, dir+"/incremental.diff", incrementalDeltaDiff)
	testkit.WriteFile(t, dir+"/review.json", review)
	if prior != "" {
		testkit.WriteFile(t, dir+"/prior-coverage.json", prior)
	}
	seedControls(t, dir)
}

const overlapFullDiff = "diff --git a/overlap.txt b/overlap.txt\nindex 1111111..2222222 100644\n" +
	"--- a/overlap.txt\n+++ b/overlap.txt\n@@ -1,10 +1,10 @@\n top\n-old line\n+new line\n bottom\n"

const overlapDeltaDiff = "diff --git a/overlap.txt b/overlap.txt\n" +
	"@@ -3,7 +3,7 @@\n c3\n c4\n-o5\n-o6\n-o7\n+n5\n+n6\n+n7\n c8\n c9\n"

func overlapReview(extra string) string {
	return `{"schema_version":"1","body":"> [!IMPORTANT]\n> Overlap gate fixture body with enough length.","approved":false,` +
		extra + `"receipts":[{"hunk":"overlap.txt\tNEW\t1\t10","quote":"new line"}],` +
		`"comments":[{"path":"overlap.txt","line":6,"side":"RIGHT",` +
		`"body":"Cited finding here with enough substance.","rigor":"walked","severity":"important"}]}`
}

func overlapBundle(t *testing.T, review, delta, prior string) {
	t.Helper()
	t.Chdir(t.TempDir())
	dir := ".verdict/state/" + coverageSlug
	testkit.WriteFile(t, dir+"/source.json", `{"head_sha":"`+coverageHead+
		`","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_ref":"work"}`)
	testkit.WriteFile(t, dir+"/full.diff", overlapFullDiff)
	testkit.WriteFile(t, dir+"/hunks.tsv", hunks.Format(hunks.Parse(overlapFullDiff)))
	testkit.WriteFile(t, dir+"/incremental.diff", delta)
	testkit.WriteFile(t, dir+"/review.json", review)
	if prior != "" {
		testkit.WriteFile(t, dir+"/prior-coverage.json", prior)
	}
	seedControls(t, dir)
}

func TestMergeIncrementalGatePassesWithPrior(t *testing.T) {
	incrementalBundle(t, incrementalReview(`"coverage":[{"file":"delta.txt","ranges":"all"}],`), incrementalPrior)
	_, warns, err := mergeCoverage(t, true)
	if err != nil {
		t.Fatalf("merge refused a delta-only attestation with recorded prior: %v", err)
	}
	got := coverageWarnings(warns)
	if len(got) != 1 || !strings.Contains(got[0], "carried 3 line(s)") {
		t.Errorf("coverage warnings = %v, want one naming the 3 carried prior lines", got)
	}
}

func TestMergeIncrementalGateRefusesUnattestedDelta(t *testing.T) {
	incrementalBundle(t, incrementalReview(`"coverage":[],`), incrementalPrior)
	_, _, err := mergeCoverage(t, true)
	ref := coverageRefusal(t, err)
	if !strings.Contains(ref.Message, "delta.txt:1-3") {
		t.Errorf("message = %q, want it to name the unattested delta", ref.Message)
	}
	if !strings.Contains(ref.Message, "50") {
		t.Errorf("message = %q, want 50%% (3 credited of 6)", ref.Message)
	}
}

func TestMergeIncrementalGateFailsClosedWithoutPrior(t *testing.T) {
	incrementalBundle(t, incrementalReview(`"coverage":[{"file":"delta.txt","ranges":"all"}],`), "")
	_, _, err := mergeCoverage(t, true)
	ref := coverageRefusal(t, err)
	if !strings.Contains(ref.Message, "notes.txt:1-3") {
		t.Errorf("message = %q, want it to name the uncredited prior range", ref.Message)
	}
}

func TestRecordIncrementalPersistsPrior(t *testing.T) {
	incrementalBundle(t, incrementalReview(`"coverage":[{"file":"delta.txt","ranges":"all"}],`), incrementalPrior)
	if ref := runCoverage(t, true, false); ref != nil {
		t.Fatalf("record refused: %v", ref)
	}
	record := decodeObject(t, ".verdict/state/"+coverageSlug+"/record.json")
	assertStoredCoverage(t, record, true,
		map[string]any{"percent": 100.0, "attested": 6.0, "total": 6.0, "gaps": 0.0})
	byFile := decodePrior(t)
	if len(byFile) != 2 {
		t.Fatalf("prior entries = %d (%v), want 2 (notes + delta union)", len(byFile), byFile)
	}
	if byFile["notes.txt"] != "1-3" || byFile["delta.txt"] != "1-3" {
		t.Errorf("prior = %v, want notes.txt:1-3 and delta.txt:1-3", byFile)
	}
	if _, _, err := mergeCoverage(t, true); err != nil {
		t.Fatalf("second merge refused on persisted prior: %v", err)
	}
}

func decodePrior(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(".verdict/state/" + coverageSlug + "/prior-coverage.json")
	if err != nil {
		t.Fatalf("read prior-coverage.json: %v", err)
	}
	var entries []struct {
		File   string `json:"file"`
		Ranges string `json:"ranges"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("decode prior-coverage.json: %v\n%s", err, raw)
	}
	byFile := make(map[string]string, len(entries))
	for _, e := range entries {
		byFile[e.File] = e.Ranges
	}
	return byFile
}

func TestRecordIncrementalRefusalKeepsPrior(t *testing.T) {
	incrementalBundle(t, incrementalReview(`"coverage":[],`), incrementalPrior)
	if ref := runCoverage(t, true, false); ref == nil || ref.Code != codeCoverageIncomplete {
		t.Fatalf("refusal = %v, want coverage-incomplete", ref)
	}
	after, err := os.ReadFile(".verdict/state/" + coverageSlug + "/prior-coverage.json")
	if err != nil {
		t.Fatalf("read prior after refusal: %v", err)
	}
	if string(after) != incrementalPrior && string(after) != incrementalPrior+"\n" {
		t.Errorf("prior after refusal = %q, want the fixture untouched", after)
	}
	if _, err := os.Stat(".verdict/state/" + coverageSlug + "/record.json"); !os.IsNotExist(err) {
		t.Error("a refused run wrote record.json")
	}
}

func TestMergeIncrementalFullOverlapRefuses(t *testing.T) {
	overlapBundle(t, overlapReview(`"coverage":[],`), overlapDeltaDiff, `[{"file":"overlap.txt","ranges":"5-7"}]`)
	_, warns, err := mergeCoverage(t, true)
	ref := coverageRefusal(t, err)
	if !strings.Contains(ref.Message, "0%") {
		t.Errorf("message = %q, want 0%% (nothing validly credited)", ref.Message)
	}
	if !strings.Contains(ref.Message, "overlap.txt:1-10") {
		t.Errorf("message = %q, want the whole-file gap", ref.Message)
	}
	if got := coverageWarnings(warns); len(got) != 0 {
		t.Errorf("coverage warnings = %v, want none (nothing carried over)", got)
	}
}

func TestMergeIncrementalPartialOverlapCarriesUnchanged(t *testing.T) {
	overlapBundle(t, overlapReview(`"coverage":[],`), overlapDeltaDiff, `[{"file":"overlap.txt","ranges":"1-10"}]`)
	_, warns, err := mergeCoverage(t, true)
	ref := coverageRefusal(t, err)
	if !strings.Contains(ref.Message, "70%") {
		t.Errorf("message = %q, want 70%% (7 of 4,8-10 credited)", ref.Message)
	}
	if !strings.Contains(ref.Message, "overlap.txt:5-7") {
		t.Errorf("message = %q, want the gap to be exactly 5-7", ref.Message)
	}
	if got := coverageWarnings(warns); len(got) != 1 || !strings.Contains(got[0], "carried 7 line(s)") {
		t.Errorf("coverage warnings = %v, want one naming the 7 carried prior lines", got)
	}
	overlapBundle(t, overlapReview(`"coverage":[{"file":"overlap.txt","ranges":"5-7"}],`), overlapDeltaDiff, `[{"file":"overlap.txt","ranges":"1-10"}]`)
	_, warns, err = mergeCoverage(t, true)
	if err != nil {
		t.Fatalf("merge refused a re-attested delta with carried prior: %v", err)
	}
	if got := coverageWarnings(warns); len(got) != 1 || !strings.Contains(got[0], "carried 7 line(s)") {
		t.Errorf("coverage warnings = %v, want one naming the 7 carried prior lines", got)
	}
}

func TestRecordPersistPriorFailureWarns(t *testing.T) {
	incrementalBundle(t,
		incrementalReview(`"coverage":[{"file":"notes.txt","ranges":"all"},{"file":"delta.txt","ranges":"all"}],`), "")
	priorPath := ".verdict/state/" + coverageSlug + "/prior-coverage.json"
	if err := os.Mkdir(priorPath, 0o750); err != nil {
		t.Fatalf("mkdir prior path: %v", err)
	}
	c := &testkit.Collector{}
	req := recordRequest(t, c, coverageSlug)
	req.Flags.RequireCoverage = true
	resp, ref := recordcore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("Run refusal: %v, want success with a prior-write warning", ref)
	}
	want := priorPath + " (record already written)"
	wants := "the recorded prior was discarded, so the next round grades without prior credit"
	if !hasWarning(resp.Warnings, want) {
		t.Errorf("warnings = %v, want one naming the failed prior write", resp.Warnings)
	}
	if !hasWarning(resp.Warnings, wants) {
		t.Errorf("warnings = %v, want one saying the prior was discarded", resp.Warnings)
	}
	if _, err := os.Stat(priorPath); !os.IsNotExist(err) {
		t.Errorf("prior-coverage.json survived a failed prior write (err=%v), want it discarded", err)
	}
	if _, err := os.Stat(".verdict/state/" + coverageSlug + "/record.json"); err != nil {
		t.Errorf("record.json missing after a committed record: %v", err)
	}
}

func TestMergeIncrementalSuffixOnWarnAndBodyLine(t *testing.T) {
	incrementalBundle(t, incrementalReview(`"coverage":[],`), incrementalPrior)
	body, warns, err := mergeCoverage(t, false)
	if err != nil {
		t.Fatalf("default posture refused a carried partial: %v", err)
	}
	got := coverageWarnings(warns)
	wantCarried := "coverage: incremental — prior attestation carried 3 line(s) over from the recorded prior round"
	wantWarn := "coverage: 50% of full hunk spans, both sides and context attested (3/6; 1 file(s) with gaps) (incremental)"
	if len(got) != 2 || got[0] != wantCarried || got[1] != wantWarn {
		t.Errorf("coverage warnings = %v, want [%q %q]", got, wantCarried, wantWarn)
	}
	lines := coverageBodyLines(body)
	wantLine := "> ⚠️ coverage: 50% of changed lines attested (unattested: delta.txt:1-3) (incremental)"
	if len(lines) != 1 || lines[0] != wantLine {
		t.Errorf("coverage body lines = %v, want exactly [%q]", lines, wantLine)
	}
}

func TestMergeIncrementalNoSuffixWithoutPriorCredit(t *testing.T) {
	incrementalBundle(t, incrementalReview(`"coverage":[],`), "")
	body, warns, err := mergeCoverage(t, false)
	if err != nil {
		t.Fatalf("default posture refused an uncredited delta: %v", err)
	}
	got := coverageWarnings(warns)
	wantNoPrior := "coverage: incremental bundle has no recorded prior coverage — grading against full hunks"
	wantWarn := "coverage: 0% of full hunk spans, both sides and context attested (0/6; 2 file(s) with gaps)"
	if len(got) != 2 || got[0] != wantNoPrior || got[1] != wantWarn {
		t.Errorf("coverage warnings = %v, want [%q %q]", got, wantNoPrior, wantWarn)
	}
	lines := coverageBodyLines(body)
	wantLine := "> ⚠️ coverage: 0% of changed lines attested (unattested: delta.txt:1-3, notes.txt:1-3)"
	if len(lines) != 1 || lines[0] != wantLine {
		t.Errorf("coverage body lines = %v, want exactly [%q]", lines, wantLine)
	}
}

const rewriteFullDiff = "diff --git a/a.ts b/a.ts\nindex 1111111..2222222 100644\n" +
	"--- a/a.ts\n+++ b/a.ts\n@@ -1,3 +1,3 @@\n-a1\n-a2\n-a3\n+a1new\n+a2new\n+a3new\n" +
	"diff --git a/b.ts b/b.ts\nindex 3333333..4444444 100644\n" +
	"--- a/b.ts\n+++ b/b.ts\n@@ -1,3 +1,3 @@\n-b1\n-b2\n-b3\n+b1new\n+b2new\n+b3new\n"

const rewriteDeltaDiff = "diff --git a/a.ts b/a.ts\n" +
	"@@ -1,3 +1,3 @@\n-a1\n-a2\n-a3\n+a1new\n+a2new\n+a3new\n"

func rewriteReview(extra string) string {
	return `{"schema_version":"1","body":"> [!IMPORTANT]\n> Rewrite gate fixture body with enough length.","approved":false,` +
		extra + `"receipts":[{"hunk":"a.ts\tNEW\t1\t3","quote":"a1new"},` +
		`{"hunk":"b.ts\tNEW\t1\t3","quote":"b1new"}],` +
		`"comments":[{"path":"b.ts","line":2,"side":"RIGHT",` +
		`"body":"Cited finding here with enough substance.","rigor":"walked","severity":"important"}]}`
}

func rewriteBundle(t *testing.T, review, prior string) {
	t.Helper()
	t.Chdir(t.TempDir())
	dir := ".verdict/state/" + coverageSlug
	testkit.WriteFile(t, dir+"/source.json", `{"head_sha":"`+coverageHead+
		`","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_ref":"work"}`)
	testkit.WriteFile(t, dir+"/full.diff", rewriteFullDiff)
	testkit.WriteFile(t, dir+"/hunks.tsv", hunks.Format(hunks.Parse(rewriteFullDiff)))
	testkit.WriteFile(t, dir+"/incremental.diff", rewriteDeltaDiff)
	testkit.WriteFile(t, dir+"/review.json", review)
	if prior != "" {
		testkit.WriteFile(t, dir+"/prior-coverage.json", prior)
	}
	seedControls(t, dir)
}

func TestRecordEmptyIncrementalRoundKeepsUnchangedPrior(t *testing.T) {
	rewriteBundle(t, rewriteReview(`"coverage":[],`),
		`[{"file":"a.ts","ranges":"1-3"},{"file":"b.ts","ranges":"1-3"}]`)
	if ref := runCoverage(t, false, false); ref != nil {
		t.Fatalf("record refused: %v", ref)
	}
	byFile := decodePrior(t)
	if byFile["b.ts"] != "1-3" {
		t.Errorf("prior = %v, want b.ts:1-3 kept (the delta never touched it)", byFile)
	}
	if _, ok := byFile["a.ts"]; ok {
		t.Errorf("prior = %v, want a.ts credit dropped (the delta re-modified it)", byFile)
	}
}

func TestRecordEmptyIncrementalRoundDropsFullyInvalidatedPrior(t *testing.T) {
	rewriteBundle(t, rewriteReview(`"coverage":[],`), `[{"file":"a.ts","ranges":"1-3"}]`)
	if ref := runCoverage(t, false, false); ref != nil {
		t.Fatalf("record refused: %v", ref)
	}
	if _, err := os.Stat(".verdict/state/" + coverageSlug + "/prior-coverage.json"); !os.IsNotExist(err) {
		t.Errorf("prior-coverage.json survived (err=%v), want it removed", err)
	}
}

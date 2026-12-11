package reportcore_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/hunks"
)

const incrementalFullDiff = "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n" +
	"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n" +
	"diff --git a/delta.txt b/delta.txt\nindex 3333333..4444444 100644\n" +
	"--- a/delta.txt\n+++ b/delta.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

const incrementalDeltaDiff = "diff --git a/delta.txt b/delta.txt\n" +
	"@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

const incrementalPrior = `[{"file":"notes.txt","ranges":"1-3"}]`

func incrementalNextFiles(review, prior string) map[string]string {
	files := map[string]string{
		"full.diff":        incrementalFullDiff,
		"hunks.tsv":        hunks.Format(hunks.Parse(incrementalFullDiff)),
		"review.json":      review,
		"incremental.diff": incrementalDeltaDiff,
	}
	if prior != "" {
		files["prior-coverage.json"] = prior
	}
	return files
}

func TestRunNextCoverageIncrementalCreditsPrior(t *testing.T) {
	review := coverageReview("delta.txt", `"coverage":[{"file":"delta.txt","ranges":"all"}],`)
	req := coverageNextRequest(t, incrementalNextFiles(review, incrementalPrior))
	resp, ref := reportcore.RunNextCoverage(req)
	if ref != nil {
		t.Fatalf("RunNextCoverage refusal: %v", ref)
	}
	if got := percentOf(resp.Coverage); got != "100" {
		t.Errorf("percent = %s, want 100 (prior credited)", got)
	}
	if resp.Coverage.Attested != 6 || resp.Coverage.Total != 6 || len(resp.Coverage.Unattested) != 0 {
		t.Errorf("coverage = %+v, want 6/6 with no gaps", resp.Coverage)
	}
	assertNextCarriesPrior(t, resp.Warnings)
}

func assertNextCarriesPrior(t *testing.T, warns []string) {
	t.Helper()
	for _, w := range warns {
		if strings.Contains(w, "carried 3 line(s)") {
			return
		}
	}
	t.Errorf("warnings = %v, want the prior-credit warning", warns)
}

func TestRunNextCoverageIncrementalFailsClosedWithoutPrior(t *testing.T) {
	review := coverageReview("delta.txt", `"coverage":[{"file":"delta.txt","ranges":"all"}],`)
	req := coverageNextRequest(t, incrementalNextFiles(review, ""))
	resp, ref := reportcore.RunNextCoverage(req)
	if ref != nil {
		t.Fatalf("RunNextCoverage refusal: %v", ref)
	}
	if got := percentOf(resp.Coverage); got != "50" {
		t.Errorf("percent = %s, want 50 (no prior recorded)", got)
	}
	warned := false
	for _, w := range resp.Warnings {
		if strings.Contains(w, "no recorded prior coverage") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("warnings = %v, want the no-prior warning", resp.Warnings)
	}
}

func gatedIncremental(t *testing.T, coverage string) (bool, core.GateDimension) {
	t.Helper()
	req := fixture(t, "[]")
	writeFile(t, ".verdict/state/5101/record.json",
		`{"schema_version":"1","status":"pr","head":"`+storeHeadSHA+`",`+
			`"evidence":{"head":"`+storeHeadSHA+`","diff_sha256":"`+strings.Repeat("0", 64)+`",`+
			`"receipts":{"total":0,"covered":0,"exempt":0,"complete":true},`+
			`"spec":{"total":0,"covered":0,"min":80,"met":true},"insufficient":false},`+
			`"coverage":`+coverage+`}`)
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Check: "informational", Coverage: "require", Live: "skip"},
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	return resp.GateFailed, dimOf(t, resp, "coverage")
}

func TestRunNextCoverageIncrementalMarkerFlipsVerdict(t *testing.T) {
	review := coverageReview("delta.txt", `"coverage":[{"file":"delta.txt","ranges":"all"}],`)
	withDelta := incrementalNextFiles(review, incrementalPrior)
	resp, ref := reportcore.RunNextCoverage(coverageNextRequest(t, withDelta))
	if ref != nil {
		t.Fatalf("RunNextCoverage refusal: %v", ref)
	}
	if got := percentOf(resp.Coverage); got != "100" {
		t.Errorf("with delta percent = %s, want 100 (prior credited)", got)
	}
	withoutDelta := incrementalNextFiles(review, incrementalPrior)
	delete(withoutDelta, "incremental.diff")
	req := coverageNextRequest(t, withoutDelta)
	resp, ref = reportcore.RunNextCoverage(req)
	if ref != nil {
		t.Fatalf("RunNextCoverage refusal: %v", ref)
	}
	if got := percentOf(resp.Coverage); got != "50" {
		t.Errorf("without delta percent = %s, want 50 (full grading, prior ignored)", got)
	}
}

func humanForNext(t *testing.T, files map[string]string) string {
	t.Helper()
	resp, ref := reportcore.RunNextCoverage(coverageNextRequest(t, files))
	if ref != nil {
		t.Fatalf("RunNextCoverage refusal: %v", ref)
	}
	return resp.Human
}

func TestRunNextCoverageIncrementalHumanSuffix(t *testing.T) {
	deltaOnly := coverageReview("delta.txt", `"coverage":[{"file":"delta.txt","ranges":"all"}],`)
	want := "coverage: 100% of full hunk spans, both sides and context (6/6 lines, 2 files) (incremental)\nunattested: (none)"
	if got := humanForNext(t, incrementalNextFiles(deltaOnly, incrementalPrior)); got != want {
		t.Errorf("human = %q, want %q", got, want)
	}
}

func TestRunNextCoverageFullRoundHasNoHumanSuffix(t *testing.T) {
	full := coverageReview("notes.txt", `"coverage":[{"file":"notes.txt","ranges":"all"},{"file":"delta.txt","ranges":"all"}],`)
	files := incrementalNextFiles(full, incrementalPrior)
	delete(files, "incremental.diff")
	want := "coverage: 100% of full hunk spans, both sides and context (6/6 lines, 2 files)\nunattested: (none)"
	if got := humanForNext(t, files); got != want {
		t.Errorf("human = %q, want %q", got, want)
	}
}

func TestRunNextCoverageIncrementalWithoutCarriedCreditHasNoSuffix(t *testing.T) {
	full := coverageReview("notes.txt", `"coverage":[{"file":"notes.txt","ranges":"all"},{"file":"delta.txt","ranges":"all"}],`)
	want := "coverage: 100% of full hunk spans, both sides and context (6/6 lines, 2 files)\nunattested: (none)"
	if got := humanForNext(t, incrementalNextFiles(full, "")); got != want {
		t.Errorf("human = %q, want %q", got, want)
	}
}

func TestRunGateCoverageIncrementalPassesWithPrior(t *testing.T) {
	failed, dim := gatedIncremental(t, `{"percent":100,"attested":6,"total":6,"files":2,"exempt":0,"gaps":0}`)
	if failed {
		t.Fatalf("GateFailed = true, want false; dimension = %+v", dim)
	}
	if dim.Status != "pass" {
		t.Errorf("coverage dimension = %+v, want a pass", dim)
	}
}

func TestRunGateCoverageIncrementalFailsOnUnattestedDelta(t *testing.T) {
	failed, dim := gatedIncremental(t, `{"percent":50,"attested":3,"total":6,"files":2,"exempt":0,"gaps":1}`)
	if !failed {
		t.Fatalf("GateFailed = false, want true; dimension = %+v", dim)
	}
	if dim.Status != "fail" {
		t.Errorf("coverage dimension = %+v, want a fail", dim)
	}
}

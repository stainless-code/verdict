package coverage

import (
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/hunks"
)

func incrementalRows() []hunks.Hunk {
	return []hunks.Hunk{
		{File: "src/prior.ts", Side: "NEW", Start: 1, End: 3},
		{File: "src/delta.ts", Side: "NEW", Start: 10, End: 12},
	}
}

const incrementalDiff = "diff --git a/src/delta.ts b/src/delta.ts\n" +
	"@@ -10,3 +10,3 @@\n top\n-old line\n+new line\n bottom\n"

const priorAll = `[{"file":"src/prior.ts","ranges":"1-3"}]`

func writeIncrementalBundle(t *testing.T, review, prior string) string {
	t.Helper()
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/review.json", review)
	writeFile(t, dir+"/incremental.diff", incrementalDiff)
	if prior != "" {
		writeFile(t, dir+"/prior-coverage.json", prior)
	}
	return dir
}

func TestEvaluateIncrementalCreditsPrior(t *testing.T) {
	dir := writeIncrementalBundle(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`, priorAll)
	got, warns, ref := Evaluate(dir, mustReview(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if got.Attested != 6 || got.Total != 6 {
		t.Fatalf("attested/total = %d/%d, want 6/6 (prior credited)", got.Attested, got.Total)
	}
	if pct(&got) != "100" {
		t.Fatalf("percent = %v, want 100", pct(&got))
	}
	if got.PriorLines != 3 {
		t.Fatalf("prior credited = %d lines, want 3", got.PriorLines)
	}
	if !got.Incremental {
		t.Fatal("Incremental = false on a delta bundle")
	}
	assertWarnContains(t, warns, "carried 3 line(s)")
}

func assertWarnContains(t *testing.T, warns []string, substr string) {
	t.Helper()
	for _, w := range warns {
		if strings.Contains(w, substr) {
			return
		}
	}
	t.Fatalf("warnings = %v, want one containing %q", warns, substr)
}

func TestEvaluateIncrementalRefusesUnattestedDelta(t *testing.T) {
	dir := writeIncrementalBundle(t, `{"coverage":[]}`, priorAll)
	got, _, ref := Evaluate(dir, mustReview(t, `{"coverage":[]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if got.Attested != 3 || got.Total != 6 {
		t.Fatalf("attested/total = %d/%d, want 3/6 (prior only)", got.Attested, got.Total)
	}
	if pct(&got) != "50" {
		t.Fatalf("percent = %v, want 50", pct(&got))
	}
	if gaps := gapMap(&got); gaps["src/delta.ts"] != "10-12" {
		t.Fatalf("delta gap = %q, want 10-12", gaps["src/delta.ts"])
	}
}

func TestEvaluateIncrementalFailsClosedWithoutPrior(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prior  string
		needle string
	}{
		{name: "absent", prior: "", needle: "coverage: incremental bundle has no recorded prior coverage — grading against full hunks"},
		{name: "empty-array", prior: "[]", needle: "coverage: incremental bundle has no recorded prior coverage — grading against full hunks"},
		{name: "unreadable", prior: "{broken", needle: "coverage: recorded prior coverage unreadable — no prior ranges credited"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertFailsClosed(t, tc.prior, tc.needle)
		})
	}
}

func assertFailsClosed(t *testing.T, prior, needle string) {
	t.Helper()
	dir := writeIncrementalBundle(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`, prior)
	got, warns, ref := Evaluate(dir, mustReview(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if got.Attested != 3 || got.Total != 6 {
		t.Fatalf("attested/total = %d/%d, want 3/6 (no credit)", got.Attested, got.Total)
	}
	if pct(&got) != "50" {
		t.Fatalf("percent = %v, want 50", pct(&got))
	}
	assertWarnContains(t, warns, needle)
}

func TestEvaluateFullIgnoresPrior(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/prior-coverage.json", priorAll)
	got, _, ref := Evaluate(dir, mustReview(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if got.Attested != 3 || pct(&got) != "50" {
		t.Fatalf("attested/percent = %d/%v, want 3/50 (prior ignored)", got.Attested, pct(&got))
	}
	if got.Incremental {
		t.Fatal("Incremental = true on a full bundle")
	}
	if got.PriorLines != 0 {
		t.Fatalf("prior credited = %d, want 0 on a full bundle", got.PriorLines)
	}
}

func TestEvaluateIncrementalPriorPartialLeavesGap(t *testing.T) {
	dir := writeIncrementalBundle(t,
		`{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`,
		`[{"file":"src/prior.ts","ranges":"1-2"}]`)
	got, _, ref := Evaluate(dir, mustReview(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if got.Attested != 5 || pct(&got) != "83" {
		t.Fatalf("attested/percent = %d/%v, want 5/83", got.Attested, pct(&got))
	}
	if gaps := gapMap(&got); gaps["src/prior.ts"] != "3" {
		t.Fatalf("prior gap = %q, want 3", gaps["src/prior.ts"])
	}
}

func TestPersistPriorRoundTrips(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	got, _, ref := Evaluate(dir, mustReview(t,
		`{"coverage":[{"file":"src/prior.ts","ranges":"1-3"},{"file":"src/delta.ts","ranges":"10-12"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if err := PersistPrior(dir, &got); err != nil {
		t.Fatalf("PersistPrior: %v", err)
	}
	writeFile(t, dir+"/incremental.diff", incrementalDiff)
	next, _, ref := Evaluate(dir, mustReview(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if pct(&next) != "100" {
		t.Fatalf("next percent = %v, want 100 from the round-tripped prior", pct(&next))
	}
}

func writeOverlapBundle(t *testing.T, rows []hunks.Hunk, delta, review, prior string) string {
	t.Helper()
	dir := writeBundle(t, rows)
	writeFile(t, dir+"/review.json", review)
	writeFile(t, dir+"/incremental.diff", delta)
	if prior != "" {
		writeFile(t, dir+"/prior-coverage.json", prior)
	}
	return dir
}

func assertCounts(t *testing.T, got *Summary, attested, total int, percent string, priorLines int) {
	t.Helper()
	if got.Attested != attested || got.Total != total {
		t.Fatalf("attested/total = %d/%d, want %d/%d", got.Attested, got.Total, attested, total)
	}
	if pct(got) != percent {
		t.Fatalf("percent = %v, want %v", pct(got), percent)
	}
	if got.PriorLines != priorLines {
		t.Fatalf("prior credited = %d lines, want %d", got.PriorLines, priorLines)
	}
}

func assertGap(t *testing.T, got *Summary, file, want string) {
	t.Helper()
	if gaps := gapMap(got); gaps[file] != want {
		t.Fatalf("gap for %s = %q, want %q", file, gaps[file], want)
	}
}

func assertNoCarriedWarn(t *testing.T, warns []string) {
	t.Helper()
	for _, w := range warns {
		if strings.Contains(w, "carried ") {
			t.Fatalf("warnings = %v, want no carried-credit line when nothing carried", warns)
		}
	}
}

func TestEvaluateIncrementalFullOverlapInvalidatesPrior(t *testing.T) {
	rows := []hunks.Hunk{{File: "src/overlap.ts", Side: "NEW", Start: 10, End: 12}}
	delta := "diff --git a/src/overlap.ts b/src/overlap.ts\n" +
		"@@ -10,3 +10,3 @@\n-a\n-b\n-c\n+x\n+y\n+z\n"
	prior := `[{"file":"src/overlap.ts","ranges":"10-12"}]`
	dir := writeOverlapBundle(t, rows, delta, `{"coverage":[]}`, prior)
	got, warns, ref := Evaluate(dir, mustReview(t, `{"coverage":[]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	assertCounts(t, &got, 0, 3, "0", 0)
	assertGap(t, &got, "src/overlap.ts", "10-12")
	assertNoCarriedWarn(t, warns)
}

func TestEvaluateIncrementalPartialOverlapCarriesUnchanged(t *testing.T) {
	rows := []hunks.Hunk{{File: "src/overlap.ts", Side: "NEW", Start: 1, End: 10}}
	delta := "diff --git a/src/overlap.ts b/src/overlap.ts\n" +
		"@@ -3,7 +3,7 @@\n c3\n c4\n-o5\n-o6\n-o7\n+n5\n+n6\n+n7\n c8\n c9\n"
	prior := `[{"file":"src/overlap.ts","ranges":"1-10"}]`
	dir := writeOverlapBundle(t, rows, delta, `{"coverage":[]}`, prior)
	got, _, ref := Evaluate(dir, mustReview(t, `{"coverage":[]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	assertCounts(t, &got, 7, 10, "70", 7)
	assertGap(t, &got, "src/overlap.ts", "5-7")
	re := writeOverlapBundle(t, rows, delta, `{"coverage":[{"file":"src/overlap.ts","ranges":"5-7"}]}`, prior)
	full, _, ref := Evaluate(re, mustReview(t, `{"coverage":[{"file":"src/overlap.ts","ranges":"5-7"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	assertCounts(t, &full, 10, 10, "100", 7)
}

func assertWrongPriorCase(t *testing.T, prior, needle string) {
	t.Helper()
	dir := writeIncrementalBundle(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`, prior)
	got, warns, ref := Evaluate(dir, mustReview(t, `{"coverage":[{"file":"src/delta.ts","ranges":"10-12"}]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	if got.Attested != 3 || got.Total != 6 || pct(&got) != "50" {
		t.Fatalf("attested/total/percent = %d/%d/%v, want 3/6/50 (corrupt prior credits nothing)",
			got.Attested, got.Total, pct(&got))
	}
	if got.PriorLines != 0 {
		t.Fatalf("prior credited = %d lines, want 0", got.PriorLines)
	}
	assertWarnContains(t, warns, needle)
}

func TestEvaluateIncrementalWrongPriorShapesFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prior  string
		needle string
	}{
		{name: "object", prior: "{}", needle: "coverage: recorded prior coverage unreadable — no prior ranges credited"},
		{name: "null", prior: "null", needle: "coverage: recorded prior coverage unreadable — no prior ranges credited"},
		{name: "string", prior: `"str"`, needle: "coverage: recorded prior coverage unreadable — no prior ranges credited"},
		{name: "missing-ranges", prior: `[{"file":"src/prior.ts"}]`, needle: "coverage: prior entry 0 has no ranges — ignored"},
		{name: "empty-ranges", prior: `[{"file":"src/prior.ts","ranges":""}]`, needle: "coverage: prior entry 0 has no ranges — ignored"},
		{name: "all-ranges", prior: `[{"file":"src/prior.ts","ranges":"all"}]`, needle: "coverage: prior entry 0 has no ranges — ignored"},
		{name: "unknown-file", prior: `[{"file":"src/gone.ts","ranges":"1-3"}]`, needle: `coverage: prior entry 0 names "src/gone.ts" with no hunks — ignored`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertWrongPriorCase(t, tc.prior, tc.needle)
		})
	}
}

const priorLiteral = `[{"file":"a.ts","ranges":"1-3"},{"file":"b.ts","ranges":"1-3"}]`

const aOnlyPrior = `[{"file":"a.ts","ranges":"1-3"}]`

const rewriteDelta = "diff --git a/a.ts b/a.ts\n" +
	"@@ -1,3 +1,3 @@\n-o1\n-o2\n-o3\n+n1\n+n2\n+n3\n"

func readPriorText(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(dir + "/prior-coverage.json")
	if err != nil {
		t.Fatalf("read prior-coverage.json: %v", err)
	}
	return string(raw)
}

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s exists (err=%v), want it removed", path, err)
	}
}

func TestPersistPriorEmptyRoundDropsStaleCredit(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/prior-coverage.json", priorLiteral+"\n")
	if err := PersistPrior(dir, &Summary{}); err != nil {
		t.Fatalf("PersistPrior empty: %v", err)
	}
	assertAbsent(t, dir+"/prior-coverage.json")
	if err := PersistPrior(dir, &Summary{}); err != nil {
		t.Fatalf("PersistPrior empty with no prior: %v", err)
	}
}

func TestPersistPriorWritesAttestedUnion(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/prior-coverage.json", priorLiteral+"\n")
	sum := &Summary{AttestedRanges: []Gap{{File: "b.ts", Ranges: "1-3"}}}
	if err := PersistPrior(dir, sum); err != nil {
		t.Fatalf("PersistPrior: %v", err)
	}
	want := `[
  {
    "file": "b.ts",
    "ranges": "1-3"
  }
]
`
	if got := readPriorText(t, dir); got != want {
		t.Errorf("prior = %q, want %q", got, want)
	}
}

func TestPersistPriorChunkedFullRoundClears(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/prior-coverage.json", priorLiteral+"\n")
	if err := PersistPrior(dir, &Summary{Chunked: true, Chunks: 2, ChunksAttested: 2}); err != nil {
		t.Fatalf("PersistPrior chunked: %v", err)
	}
	assertAbsent(t, dir+"/prior-coverage.json")
}

func TestPersistPriorChunkedIncrementalTranslates(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/prior-coverage.json", priorLiteral+"\n")
	writeFile(t, dir+"/incremental.diff", rewriteDelta)
	if err := PersistPrior(dir, &Summary{Chunked: true, Chunks: 2, ChunksAttested: 1}); err != nil {
		t.Fatalf("PersistPrior chunked incremental: %v", err)
	}
	want := `[
  {
    "file": "b.ts",
    "ranges": "1-3"
  }
]
`
	if got := readPriorText(t, dir); got != want {
		t.Errorf("prior = %q, want %q (a.ts credit dropped, b.ts kept)", got, want)
	}
}

func TestPersistPriorChunkedIncrementalAllInvalidatedClears(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/prior-coverage.json", aOnlyPrior+"\n")
	writeFile(t, dir+"/incremental.diff", rewriteDelta)
	if err := PersistPrior(dir, &Summary{Chunked: true, Chunks: 1, ChunksAttested: 1}); err != nil {
		t.Fatalf("PersistPrior chunked incremental: %v", err)
	}
	assertAbsent(t, dir+"/prior-coverage.json")
}

func TestPersistPriorChunkedCorruptPriorClears(t *testing.T) {
	dir := writeBundle(t, incrementalRows())
	writeFile(t, dir+"/prior-coverage.json", `[{"file":"a.ts","ranges":"all"}]`)
	writeFile(t, dir+"/incremental.diff", rewriteDelta)
	if err := PersistPrior(dir, &Summary{Chunked: true, Chunks: 1, ChunksAttested: 1}); err != nil {
		t.Fatalf("PersistPrior chunked incremental: %v", err)
	}
	assertAbsent(t, dir+"/prior-coverage.json")
}

func shiftCase(t *testing.T, rows []hunks.Hunk, delta, prior string) (Summary, []string) {
	t.Helper()
	dir := writeBundle(t, rows)
	writeFile(t, dir+"/incremental.diff", delta)
	if prior != "" {
		writeFile(t, dir+"/prior-coverage.json", prior)
	}
	got, warns, ref := Evaluate(dir, mustReview(t, `{"coverage":[]}`), notGenerated)
	if ref != nil {
		t.Fatalf("Evaluate refused: %v", ref)
	}
	return got, warns
}

func TestEvaluateIncrementalInsertionShiftsPrior(t *testing.T) {
	delta := "diff --git a/src/prior.ts b/src/prior.ts\n" +
		"@@ -0,0 +1,1 @@\n+inserted\n"
	got, warns := shiftCase(t, []hunks.Hunk{{File: "src/prior.ts", Side: "NEW", Start: 10, End: 13}}, delta, aTenTo12)
	assertCounts(t, &got, 3, 4, "75", 3)
	assertGap(t, &got, "src/prior.ts", "10")
	assertWarnContains(t, warns, "carried 3 line(s)")
}

const aTenTo12 = `[{"file":"src/prior.ts","ranges":"10-12"}]`

func TestEvaluateIncrementalDeletionShiftsPrior(t *testing.T) {
	delta := "diff --git a/src/prior.ts b/src/prior.ts\n" +
		"@@ -5,1 +4,0 @@\n-gone\n"
	got, _ := shiftCase(t, []hunks.Hunk{{File: "src/prior.ts", Side: "NEW", Start: 9, End: 12}}, delta, aTenTo12)
	assertCounts(t, &got, 3, 4, "75", 3)
	assertGap(t, &got, "src/prior.ts", "12")
}

func TestEvaluateIncrementalHunkDropsRewrittenLines(t *testing.T) {
	delta := "diff --git a/src/prior.ts b/src/prior.ts\n" +
		"@@ -4,3 +4,4 @@\n c4\n-o5\n+n5\n+n6\n c6\n"
	got, _ := shiftCase(t, []hunks.Hunk{{File: "src/prior.ts", Side: "NEW", Start: 4, End: 7}}, delta,
		`[{"file":"src/prior.ts","ranges":"4-6"}]`)
	assertCounts(t, &got, 2, 4, "50", 2)
	assertGap(t, &got, "src/prior.ts", "5-6")
	if got.AttestedRanges[0].Ranges != "4,7" {
		t.Errorf("persisted ranges = %q, want %q", got.AttestedRanges[0].Ranges, "4,7")
	}
}

func TestEvaluateIncrementalUntouchedFileCarries(t *testing.T) {
	delta := "diff --git a/src/other.ts b/src/other.ts\n" +
		"@@ -0,0 +1,2 @@\n+one\n+two\n"
	got, _ := shiftCase(t, []hunks.Hunk{{File: "src/prior.ts", Side: "NEW", Start: 10, End: 12}}, delta, aTenTo12)
	assertCounts(t, &got, 3, 3, "100", 3)
	if len(got.Unattested) != 0 {
		t.Errorf("gaps = %v, want none (the untouched file keeps every attested line)", got.Unattested)
	}
}

func TestEvaluateIncrementalUnmappableFileWithholdsCredit(t *testing.T) {
	delta := "diff --git a/src/prior.ts b/src/prior.ts\n" +
		"Binary files a/src/prior.ts and b/src/prior.ts differ\n"
	got, warns := shiftCase(t, []hunks.Hunk{{File: "src/prior.ts", Side: "NEW", Start: 10, End: 12}}, delta, aTenTo12)
	assertCounts(t, &got, 0, 3, "0", 0)
	assertGap(t, &got, "src/prior.ts", "10-12")
	assertWarnContains(t, warns, "prior credit withheld for that file")
}

func TestEvaluateIncrementalMalformedHunkWithholdsCredit(t *testing.T) {
	delta := "diff --git a/src/prior.ts b/src/prior.ts\n" +
		"@@ -3,5 +5,3 @@\n top\n-old line\n+new line\n bottom\n"
	got, warns := shiftCase(t, []hunks.Hunk{{File: "src/prior.ts", Side: "NEW", Start: 10, End: 12}}, delta, aTenTo12)
	assertCounts(t, &got, 0, 3, "0", 0)
	assertWarnContains(t, warns, "prior credit withheld for that file")
}

func TestEvaluateIncrementalDeletedFileWithholdsCredit(t *testing.T) {
	delta := "diff --git a/src/prior.ts b/src/prior.ts\n" +
		"deleted file mode 100644\n--- a/src/prior.ts\n+++ /dev/null\n" +
		"@@ -10,3 +0,0 @@\n-a\n-b\n-c\n"
	got, warns := shiftCase(t, []hunks.Hunk{{File: "src/prior.ts", Side: "OLD", Start: 10, End: 12}}, delta, aTenTo12)
	if len(got.AttestedRanges) != 0 {
		t.Errorf("attested ranges = %v, want none (the file is gone)", got.AttestedRanges)
	}
	assertWarnContains(t, warns, "prior credit withheld for that file")
}

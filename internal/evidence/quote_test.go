package evidence_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/evidence"
)

func TestNormalizeQuote(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		in        string
		wantText  string
		wantLines []string
	}{
		{
			name:      "crlf zero-width space collapse and trim blank ends",
			in:        "\r\n  \t \r\n\tfoo\u200bbar\u00a0  baz  \r\n   \r\n  qux\t\tquux \r\n\r\n",
			wantText:  "foobar baz\n\nqux quux",
			wantLines: []string{"foobar baz", "", "qux quux"},
		},
		{
			name:      "only whitespace and zero-width spaces",
			in:        " \t\u200b\r\n  ",
			wantText:  "",
			wantLines: nil,
		},
		{
			name:      "preserves punctuation case and markdown fence literally",
			in:        "```go\nReturnVal(X, Y)\n```",
			wantText:  "```go\nReturnVal(X, Y)\n```",
			wantLines: []string{"```go", "ReturnVal(X, Y)", "```"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertNormalized(t, tc.in, tc.wantText, tc.wantLines)
		})
	}
}

func assertNormalized(t *testing.T, in, wantText string, wantLines []string) {
	t.Helper()
	gotText, gotLines := evidence.NormalizeQuote(in)
	if gotText != wantText {
		t.Fatalf("NormalizeQuote text = %q, want %q", gotText, wantText)
	}
	if !slices.Equal(gotLines, wantLines) {
		t.Fatalf("NormalizeQuote lines = %q, want %q", gotLines, wantLines)
	}
}

func TestMatchQuoteA2(t *testing.T) {
	t.Parallel()
	diff := "" +
		"diff --git a/pkg/service.go b/pkg/service.go\n" +
		"index 1111111..2222222 100644\n" +
		"--- a/pkg/service.go\n" +
		"+++ b/pkg/service.go\n" +
		"@@ -10,12 +10,12 @@ func handle(ctx context.Context) error {\n" +
		" \tline10 := alpha()\n" +
		" \tline11 := beta()\n" +
		" \tline12 := gamma()\n" +
		" \tline13 := delta()\n" +
		"-\toldRemovedSecretCheck(userToken)\n" +
		"+\tresult := computePrimaryDigest(payload, salt)\n" +
		" \tif result == \"\" {\n" +
		" \t\treturn errEmptyDigest\n" +
		" \t}\n" +
		" \tline18 := omega()\n" +
		" \tline19 := zeta()\n" +
		" \tline20 := theta()\n" +
		" \tline21 := iota()\n" +
		"@@ -40,3 +40,3 @@ func cleanup() {\n" +
		" \tcloseChannel()\n" +
		"-\tflushLegacyBuffer()\n" +
		"+\tflushActiveBuffer()\n" +
		" \treturn\n" +
		"diff --git a/pkg/gone.go b/pkg/gone.go\n" +
		"deleted file mode 100644\n" +
		"--- a/pkg/gone.go\n" +
		"+++ /dev/null\n" +
		"@@ -1,2 +0,0 @@\n" +
		"-package gone\n" +
		"-func removedForever() {}\n" +
		"diff --git a/pkg/short.go b/pkg/short.go\n" +
		"--- a/pkg/short.go\n" +
		"+++ b/pkg/short.go\n" +
		"@@ -1,3 +1,3 @@\n" +
		"-\tx := compute(0)\n" +
		"+\tx := compute(1)\n" +
		" \treturn\n" +
		" }\n"

	idx := evidence.IndexDiff([]byte(diff))

	tests := []struct {
		name       string
		wantStatus string
		wantReason string
		req        evidence.QuoteRequest
	}{
		{
			name: "exact single line default right side",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  14,
				Quote: "result := computePrimaryDigest(payload, salt)",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "normalization crlf u200b tabs and blank ends",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  14,
				Quote: "\r\n  result\u200b :=\tcomputePrimaryDigest(payload,   salt) \r\n",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "fabricated quote fails with text-differs",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  14,
				Quote: "result := fabricatedFunction(payload)",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "off-by-3 above matches",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  17,
				Quote: "result := computePrimaryDigest(payload, salt)",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "off-by-3 below matches",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  11,
				Quote: "result := computePrimaryDigest(payload, salt)",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "off-by-4 above fails",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  18,
				Quote: "result := computePrimaryDigest(payload, salt)",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "off-by-4 below fails",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  10,
				Quote: "result := computePrimaryDigest(payload, salt)",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "short fragment 11 non-space chars fails as substring",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  14,
				Quote: "computePrim",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "short fragment with spaces still only 11 non-space chars fails",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  14,
				Quote: "result := com",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "short full line under 12 chars matches exactly",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  17,
				Quote: "}",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "long fragment 12 non-space chars matches as substring",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  14,
				Quote: "computePrima",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "multi-line partial first suffix exact interior partial last prefix without start_line",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  16,
				Quote: "computePrimaryDigest(payload, salt)\nif result == \"\" {\nreturn errEmpty",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "multi-line mismatched interior fails",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  16,
				Quote: "computePrimaryDigest(payload, salt)\nif result != \"\" {\nreturn errEmpty",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "multi-line interior strict substring fails",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  16,
				Quote: "computePrimaryDigest(payload, salt)\nresult == \"\"\nreturn errEmpty",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "multi-line trivial partial quote under 12 non-space chars fails (A2b)",
			req: evidence.QuoteRequest{
				Path:  "pkg/short.go",
				Line:  2,
				Quote: ")\nreturn",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "multi-line partial quote with 11 non-space chars fails (A2b)",
			req: evidence.QuoteRequest{
				Path:  "pkg/short.go",
				Line:  2,
				Quote: "te(1)\nreturn",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "multi-line partial quote with 12 non-space chars verifies (A2b)",
			req: evidence.QuoteRequest{
				Path:  "pkg/short.go",
				Line:  2,
				Quote: "ute(1)\nreturn",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "multi-line exact whole lines under 12 non-space chars verifies (A2b)",
			req: evidence.QuoteRequest{
				Path:  "pkg/short.go",
				Line:  3,
				Quote: "return\n}",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "exact single closing brace verifies (A2b)",
			req: evidence.QuoteRequest{
				Path:  "pkg/short.go",
				Line:  3,
				Quote: "}",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "multi-line first line not a suffix fails",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  15,
				Quote: "result := computePrimary\nif result == \"\" {",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "multi-line last line not a prefix fails",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  16,
				Quote: "if result == \"\" {\nerrEmptyDigest",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "left side matches deleted line",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Side:  "LEFT",
				Line:  14,
				Quote: "oldRemovedSecretCheck(userToken)",
			},
			wantStatus: "verified",
			wantReason: "",
		},
		{
			name: "left side rejects added line",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Side:  "LEFT",
				Line:  14,
				Quote: "result := computePrimaryDigest(payload, salt)",
			},
			wantStatus: "unverified",
			wantReason: "text-differs",
		},
		{
			name: "deleted line quoted on right side returns deleted-line",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Side:  "RIGHT",
				Line:  14,
				Quote: "oldRemovedSecretCheck(userToken)",
			},
			wantStatus: "unverified",
			wantReason: "deleted-line",
		},
		{
			name: "quote crossing hunks with start_line returns range-crosses-hunks",
			req: evidence.QuoteRequest{
				Path:      "pkg/service.go",
				StartLine: 21,
				Line:      40,
				Quote:     "line21 := iota()\ncloseChannel()",
			},
			wantStatus: "unverified",
			wantReason: "range-crosses-hunks",
		},
		{
			name: "quote crossing hunks without start_line returns range-crosses-hunks",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  40,
				Quote: "line21 := iota()\ncloseChannel()",
			},
			wantStatus: "unverified",
			wantReason: "range-crosses-hunks",
		},
		{
			name: "path not in bundle",
			req: evidence.QuoteRequest{
				Path:  "pkg/missing.go",
				Line:  1,
				Quote: "anything",
			},
			wantStatus: "unverified",
			wantReason: "path-not-in-bundle",
		},
		{
			name: "line not in bundle",
			req: evidence.QuoteRequest{
				Path:  "pkg/service.go",
				Line:  200,
				Quote: "result := computePrimaryDigest(payload, salt)",
			},
			wantStatus: "unverified",
			wantReason: "line-not-in-bundle",
		},
		{
			name: "deleted file on right returns file-absent-at-head",
			req: evidence.QuoteRequest{
				Path:  "pkg/gone.go",
				Side:  "RIGHT",
				Line:  2,
				Quote: "func removedForever() {}",
			},
			wantStatus: "unverified",
			wantReason: "file-absent-at-head",
		},
		{
			name: "deleted file on left verifies",
			req: evidence.QuoteRequest{
				Path:  "pkg/gone.go",
				Side:  "LEFT",
				Line:  2,
				Quote: "func removedForever() {}",
			},
			wantStatus: "verified",
			wantReason: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := evidence.MatchQuote(idx, tc.req)
			if got.Status != tc.wantStatus || got.Reason != tc.wantReason {
				t.Fatalf("MatchQuote = {Status:%q Reason:%q}, want {Status:%q Reason:%q}",
					got.Status, got.Reason, tc.wantStatus, tc.wantReason)
			}
		})
	}
}

const diffPositionFixture = `patch preamble
diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -400,3 +600,3 @@
 context before
-old value
\ No newline at end of file
+new value := readConfig()
 context after
@@ -501 +701 @@
-old second hunk
+new second hunk
diff --git a/b.go b/b.go
--- a/b.go
+++ b/b.go
@@ -800 +900 @@
-old value
+new value := readConfig()
`

func TestMatchQuoteDiffPosition(t *testing.T) {
	t.Parallel()
	idx := evidence.IndexDiff([]byte(diffPositionFixture))
	tests := []struct {
		name string
		req  evidence.QuoteRequest
		want evidence.QuoteResult
	}{
		{
			name: "NEW position uses the existing fragment rule",
			req:  evidence.QuoteRequest{Path: "a.go", Line: 9, Quote: "value := readConfig()"},
			want: evidence.QuoteResult{Status: "verified", HunkKey: "a.go\tNEW\t600\t602", MatchFrom: 601, MatchTo: 601, Translated: true},
		},
		{
			name: "OLD position",
			req:  evidence.QuoteRequest{Path: "a.go", Side: "LEFT", Line: 7, Quote: "old value"},
			want: evidence.QuoteResult{Status: "verified", HunkKey: "a.go\tNEW\t600\t602", MatchFrom: 401, MatchTo: 401, Translated: true},
		},
		{
			name: "range skips lines from the opposite side and the marker",
			req:  evidence.QuoteRequest{Path: "a.go", StartLine: 6, Line: 10, Quote: "context before\nnew value := readConfig()\ncontext after"},
			want: evidence.QuoteResult{Status: "verified", HunkKey: "a.go\tNEW\t600\t602", MatchFrom: 600, MatchTo: 602, Translated: true},
		},
		{
			name: "second hunk",
			req:  evidence.QuoteRequest{Path: "a.go", Line: 13, Quote: "new second hunk"},
			want: evidence.QuoteResult{Status: "verified", HunkKey: "a.go\tNEW\t701\t701", MatchFrom: 701, MatchTo: 701, Translated: true},
		},
		{
			name: "source line still verifies",
			req:  evidence.QuoteRequest{Path: "a.go", Line: 601, Quote: "new value := readConfig()"},
			want: evidence.QuoteResult{Status: "verified", HunkKey: "a.go\tNEW\t600\t602", MatchFrom: 601, MatchTo: 601},
		},
		{
			name: "same quote at a position in another file",
			req:  evidence.QuoteRequest{Path: "a.go", Line: 19, Quote: "new value := readConfig()"},
			want: evidence.QuoteResult{Status: "unverified", Reason: "line-not-in-bundle"},
		},
		{
			name: "position on a different line in the same hunk",
			req:  evidence.QuoteRequest{Path: "a.go", Line: 10, Quote: "new value := readConfig()"},
			want: evidence.QuoteResult{Status: "unverified", Reason: "line-not-in-bundle"},
		},
		{
			name: "position on the opposite side",
			req:  evidence.QuoteRequest{Path: "a.go", Side: "LEFT", Line: 9, Quote: "old value"},
			want: evidence.QuoteResult{Status: "unverified", Reason: "line-not-in-bundle"},
		},
		{
			name: "position on a no-newline marker",
			req:  evidence.QuoteRequest{Path: "a.go", Line: 8, Quote: "new value := readConfig()"},
			want: evidence.QuoteResult{Status: "unverified", Reason: "line-not-in-bundle"},
		},
		{
			name: "range end does not match the quote",
			req:  evidence.QuoteRequest{Path: "a.go", StartLine: 6, Line: 9, Quote: "context before\nnew value := readConfig()\ncontext after"},
			want: evidence.QuoteResult{Status: "unverified", Reason: "line-not-in-bundle"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := evidence.MatchQuote(idx, tc.req); got != tc.want {
				t.Errorf("MatchQuote(%+v) = %+v, want %+v", tc.req, got, tc.want)
			}
		})
	}
}

func TestMatchQuoteDiffPositionAfterSourceCheck(t *testing.T) {
	t.Parallel()
	idx := evidence.IndexDiff([]byte(`diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -9 +9 @@
-old input
+first := readConfigValue()
@@ -700 +700 @@
-old output
+second := readConfigValue()
`))
	tests := []struct {
		name  string
		quote string
		want  evidence.QuoteResult
	}{
		{
			name:  "source line takes priority over an identical diff fragment",
			quote: "readConfigValue()",
			want:  evidence.QuoteResult{Status: "verified", HunkKey: "a.go\tNEW\t9\t9", MatchFrom: 9, MatchTo: 9},
		},
		{
			name:  "diff position can recover from different text at the same source line",
			quote: "second := readConfigValue()",
			want:  evidence.QuoteResult{Status: "verified", HunkKey: "a.go\tNEW\t700\t700", MatchFrom: 700, MatchTo: 700, Translated: true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := evidence.QuoteRequest{Path: "a.go", Line: 9, Quote: tc.quote}
			if got := evidence.MatchQuote(idx, req); got != tc.want {
				t.Errorf("MatchQuote(%+v) = %+v, want %+v", req, got, tc.want)
			}
		})
	}
}

func TestMatchQuoteBounds(t *testing.T) {
	t.Parallel()
	var body strings.Builder
	body.WriteString("diff --git a/big.go b/big.go\n--- a/big.go\n+++ b/big.go\n@@ -0,0 +1,66 @@\n")
	lines64 := make([]string, 64)
	for i := range 64 {
		ln := "lineValue := " + strings.Repeat("x", 10)
		lines64[i] = ln
		body.WriteString("+" + ln + "\n")
	}
	body.WriteString("+" + strings.Repeat("a", 8192) + "\n")
	body.WriteString("+" + strings.Repeat("b", 8193) + "\n")

	idx := evidence.IndexDiff([]byte(body.String()))
	lines65 := append(slices.Clone(lines64), "extraLine")

	assertQuoteOutcome(t, idx, evidence.QuoteRequest{Path: "big.go", Line: 1, Quote: strings.Join(lines64, "\n")}, "verified", "")
	assertQuoteOutcome(t, idx, evidence.QuoteRequest{Path: "big.go", Line: 1, Quote: strings.Join(lines65, "\n")}, "unverified", "quote-too-large")
	assertQuoteOutcome(t, idx, evidence.QuoteRequest{Path: "big.go", Line: 65, Quote: strings.Repeat("a", 8192)}, "verified", "")
	assertQuoteOutcome(t, idx, evidence.QuoteRequest{Path: "big.go", Line: 66, Quote: strings.Repeat("b", 8193)}, "unverified", "quote-too-large")
}

func assertQuoteOutcome(t *testing.T, idx *evidence.DiffIndex, req evidence.QuoteRequest, wantStatus, wantReason string) {
	t.Helper()
	got := evidence.MatchQuote(idx, req)
	if got.Status != wantStatus || got.Reason != wantReason {
		t.Fatalf("MatchQuote = {Status:%q Reason:%q}, want {Status:%q Reason:%q}",
			got.Status, got.Reason, wantStatus, wantReason)
	}
}

// spacedDiff has two hunks with a gap between them: lines 10-12 and 20-22.
const spacedDiff = "" +
	"diff --git a/pkg/spaced.go b/pkg/spaced.go\n" +
	"--- a/pkg/spaced.go\n" +
	"+++ b/pkg/spaced.go\n" +
	"@@ -10,3 +10,3 @@\n" +
	" \tfirstContext := alpha()\n" +
	"+\tsecondAdded := beta()\n" +
	" \tthirdContext := gamma()\n" +
	"@@ -20,3 +20,3 @@\n" +
	" \tfourthContext := delta()\n" +
	"+\tfifthAdded := epsilon()\n" +
	" \tsixthContext := zeta()\n"

// TestMatchQuoteInvalidRange proves R9: a start_line before the line it starts
// from, or a negative start_line, is reported as range-invalid instead of
// being repaired into a window the agent never asked for.
func TestMatchQuoteInvalidRange(t *testing.T) {
	t.Parallel()
	idx := evidence.IndexDiff([]byte(spacedDiff))
	tests := []struct {
		name string
		req  evidence.QuoteRequest
	}{
		{
			name: "start after line",
			req: evidence.QuoteRequest{
				Path: "pkg/spaced.go", StartLine: 12, Line: 11,
				Quote: "secondAdded := beta()",
			},
		},
		{
			name: "negative start",
			req: evidence.QuoteRequest{
				Path: "pkg/spaced.go", StartLine: -1, Line: 11,
				Quote: "secondAdded := beta()",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertQuoteOutcome(t, idx, tc.req, "unverified", "range-invalid")
		})
	}
	// The same quote with no start_line, or with start at the line, verifies:
	// the guard rejects impossible ranges, not ordinary ones.
	assertQuoteOutcome(t, idx, evidence.QuoteRequest{
		Path: "pkg/spaced.go", Line: 11,
		Quote: "secondAdded := beta()",
	}, "verified", "")
	assertQuoteOutcome(t, idx, evidence.QuoteRequest{
		Path: "pkg/spaced.go", StartLine: 11, Line: 11,
		Quote: "secondAdded := beta()",
	}, "verified", "")
}

// TestMatchQuoteEmptyAndGapReasons proves R10: an empty quote differs, and a
// cited line that falls between two hunks is not in the bundle — neither is
// reported as a range crossing hunks.
func TestMatchQuoteEmptyAndGapReasons(t *testing.T) {
	t.Parallel()
	idx := evidence.IndexDiff([]byte(spacedDiff))
	tests := []struct {
		name       string
		wantReason string
		req        evidence.QuoteRequest
	}{
		{
			name:       "empty quote",
			req:        evidence.QuoteRequest{Path: "pkg/spaced.go", Line: 11, Quote: ""},
			wantReason: "text-differs",
		},
		{
			name: "line in the gap between hunks",
			req: evidence.QuoteRequest{
				Path: "pkg/spaced.go", Line: 16,
				Quote: "secondAdded := beta()",
			},
			wantReason: "line-not-in-bundle",
		},
		{
			// The stitched quote matches lines 12 and 20, which really do span
			// two hunks; the cited line 16 is in neither, so it is absent from
			// the bundle rather than a crossing range.
			name: "gap line with a quote that stitches two hunks",
			req: evidence.QuoteRequest{
				Path: "pkg/spaced.go", Line: 16,
				Quote: "thirdContext := gamma()\nfourthContext := delta()",
			},
			wantReason: "line-not-in-bundle",
		},
		{
			name: "range spanning two hunks still crosses them",
			req: evidence.QuoteRequest{
				Path: "pkg/spaced.go", StartLine: 12, Line: 20,
				Quote: "thirdContext := gamma()\nfourthContext := delta()",
			},
			wantReason: "range-crosses-hunks",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertQuoteOutcome(t, idx, tc.req, "unverified", tc.wantReason)
		})
	}
}

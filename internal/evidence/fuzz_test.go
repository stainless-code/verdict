package evidence_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/evidence"
)

func FuzzMatchQuote(f *testing.F) {
	f.Add(
		"diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,3 @@\n ctx\n-old\n+newLineWithLongText\n end\n",
		"a.go",
		"RIGHT",
		2,
		0,
		"newLineWithLongText",
	)
	f.Add(
		"diff --git a/del.go b/del.go\ndeleted file mode 100644\n--- a/del.go\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-a\n-b\n",
		"del.go",
		"LEFT",
		1,
		1,
		"a\nb",
	)
	f.Add(
		"diff --git \"a/h\\303\\251llo\" \"b/h\\303\\251llo\"\n@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n",
		"héllo",
		"",
		1,
		0,
		"new",
	)
	f.Add(
		"diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,3 +1,3 @@\n ctx\n-old\n+newLineWithLongText\n end\n",
		"a.go",
		"RIGHT",
		2,
		31,
		"newLineWithLongText",
	)

	f.Add(
		"diff --git a/z.go b/z.go\n--- a/z.go\n+++ b/z.go\n@@ -0,0 +0,9 @@\n+zeroNumberedLine\n+b\n+c\n+d\n+e\n+f\n+g\n+h\n+i\n",
		"z.go",
		"RIGHT",
		8,
		0,
		"zeroNumberedLine",
	)
	f.Add(diffPositionFixture, "a.go", "RIGHT", 9, 0, "value := readConfig()")
	f.Add(diffPositionFixture, "a.go", "LEFT", 7, 0, "old value")
	f.Add(diffPositionFixture, "a.go", "RIGHT", 10, 6, "context before\nnew value := readConfig()\ncontext after")

	f.Fuzz(func(t *testing.T, diff, path, side string, line, startLine int, quote string) {
		idx := evidence.IndexDiff([]byte(diff))
		req := evidence.QuoteRequest{
			Path:      path,
			Side:      side,
			Line:      line,
			StartLine: startLine,
			Quote:     quote,
		}
		res := evidence.MatchQuote(idx, req)
		assertValidQuoteResult(t, res)
		if res.Translated {
			assertTranslatedQuoteMatches(t, idx, req, res)
		}
		if res.Reason == "text-differs" || res.Reason == "line-not-in-bundle" {
			assertNamedLineVerifies(t, idx, req)
		}
	})
}

func assertTranslatedQuoteMatches(t *testing.T, idx *evidence.DiffIndex, req evidence.QuoteRequest, res evidence.QuoteResult) {
	t.Helper()
	req.Line, req.StartLine = res.MatchFrom, 0
	loc, searched := evidence.LocateQuote(idx, req)
	if !res.Verified() || !searched || loc.Matches == 0 || loc.Nearest != res.MatchFrom {
		t.Fatalf("translated quote = %+v, no exact match at source line %d (location %+v)", res, res.MatchFrom, loc)
	}
}

func assertNamedLineVerifies(t *testing.T, idx *evidence.DiffIndex, req evidence.QuoteRequest) {
	t.Helper()
	loc, _ := evidence.LocateQuote(idx, req)
	if loc.Matches == 0 {
		return
	}
	req.Line, req.StartLine = loc.Nearest, 0
	if got := evidence.MatchQuote(idx, req); got.Status != "verified" {
		t.Fatalf("citing the named line %d = %+v, want verified", req.Line, got)
	}
}

func assertValidQuoteResult(t *testing.T, res evidence.QuoteResult) {
	t.Helper()
	switch res.Status {
	case "verified":
		if res.Reason != "" {
			t.Fatalf("verified result carried reason %q", res.Reason)
		}
		if res.MatchTo < res.MatchFrom {
			t.Fatalf("verified result has inverted match span %d..%d", res.MatchFrom, res.MatchTo)
		}
	case "unverified":
		if !isKnownQuoteReason(res.Reason) {
			t.Fatalf("unverified result has unknown reason %q", res.Reason)
		}
	default:
		t.Fatalf("unexpected status %q (never unchecked)", res.Status)
	}
}

func isKnownQuoteReason(reason string) bool {
	switch reason {
	case "path-not-in-bundle",
		"ambiguous-path",
		"line-not-in-bundle",
		"file-absent-at-head",
		"range-crosses-hunks",
		"deleted-line",
		"quote-too-large",
		"text-differs",
		"range-invalid":
		return true
	default:
		return false
	}
}

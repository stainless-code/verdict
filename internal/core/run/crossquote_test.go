package run

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/jq"
)

// crossLocateDiff changes a.go in two hunks, NEW lines 1-6 and 30-31, with a
// gap between them.
const crossLocateDiff = "diff --git a/a.go b/a.go\n" +
	"--- a/a.go\n" +
	"+++ b/a.go\n" +
	"@@ -1,6 +1,6 @@\n" +
	" open the session\n" +
	"-drop the legacy cache entry\n" +
	"+store the fresh cache entry\n" +
	" read the manifest\n" +
	" verify the checksum(payload)\n" +
	" retry the upload once\n" +
	" retry the upload once\n" +
	"@@ -30,2 +30,2 @@\n" +
	" close the session cleanly\n" +
	"+report the final status\n"

// TestCrossQuoteProblemLocatesQuote proves a cross-check quote refused for its
// text or its line ends with the same answer a finding quote gets, under the
// unchanged code, and that no other refusal and no unknown side get one.
func TestCrossQuoteProblemLocatesQuote(t *testing.T) {
	t.Parallel()
	const mismatch = `quote does not match full.diff at "a.go":`
	idx := evidence.IndexDiff([]byte(crossLocateDiff))
	tests := []struct {
		name string
		side string
		text string
		code string
		want string
		line int
	}{
		{
			name: "right text at the wrong line", side: "RIGHT", line: 30,
			text: "verify the checksum(payload)", code: "quote-mismatch",
			want: mismatch + `30 (text-differs) — quote matches "a.go":4, cited 30`,
		},
		{
			name: "two matches", side: "RIGHT", line: 1,
			text: "retry the upload once", code: "quote-mismatch",
			want: mismatch + `1 (text-differs) — quote matches "a.go":5, cited 1 (nearest of 2 matches)`,
		},
		{
			name: "unmatched text", side: "RIGHT", line: 1,
			text: "a line the diff never carried", code: "quote-mismatch",
			want: mismatch + `1 (text-differs) — quote matches no line in "a.go"`,
		},
		{
			name: "a line in the gap", side: "RIGHT", line: 18,
			text: "report the final status", code: "quote-not-checkable",
			want: mismatch + `18 (line-not-in-bundle) — quote matches "a.go":31, cited 18`,
		},
		{
			name: "a left citation searches the old side", side: "LEFT", line: 18,
			text: "drop the legacy cache entry", code: "quote-not-checkable",
			want: mismatch + `18 (line-not-in-bundle) — quote matches "a.go":2, cited 18`,
		},
		{
			name: "a deleted line cited right", side: "RIGHT", line: 2,
			text: "drop the legacy cache entry", code: "quote-mismatch",
			want: mismatch + "2 (deleted-line)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			quote := jq.NewObj("path", "a.go", "side", tc.side,
				"line", json.Number(strconv.Itoa(tc.line)), "text", tc.text)
			problems := crossQuoteProblems(idx, "$.results[0].quote", "confirmed", quote)
			if len(problems) != 1 || problems[0].Code != tc.code || problems[0].Message != tc.want {
				t.Fatalf("problems = %+v, want one %s saying %q", problems, tc.code, tc.want)
			}
		})
	}
}

// TestCrossQuoteUnknownSideHasNoLocation proves a side that is neither one, an
// empty one included, is refused without a location: both sides are matched, so
// there is no cited side to answer for.
func TestCrossQuoteUnknownSideHasNoLocation(t *testing.T) {
	t.Parallel()
	idx := evidence.IndexDiff([]byte(crossLocateDiff))
	for _, side := range []string{"", "new"} {
		quote := jq.NewObj("path", "a.go", "side", side,
			"line", json.Number("30"), "text", "verify the checksum(payload)")
		problems := crossQuoteProblems(idx, "$.results[0].quote", "confirmed", quote)
		want := `quote does not match full.diff at "a.go":30 (text-differs)`
		if len(problems) != 2 || problems[1].Message != want {
			t.Errorf("side %q: problems = %+v, want the second to say %q", side, problems, want)
		}
	}
}

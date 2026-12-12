package run

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/jq"
)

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

func TestCrossRowEvidenceLengthBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		evidence string
		want     int
	}{
		{name: "nine characters", evidence: strings.Repeat("x", 9), want: 1},
		{name: "ten characters", evidence: strings.Repeat("x", 10)},
		{name: "nine wide runes", evidence: strings.Repeat("é", 9), want: 1},
		{name: "ten wide runes", evidence: strings.Repeat("é", 10)},
		{name: "five hundred characters", evidence: strings.Repeat("x", 500)},
		{name: "five hundred one characters", evidence: strings.Repeat("x", 501), want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkCrossEvidence(t, tc.evidence, tc.want)
		})
	}
}

func checkCrossEvidence(t *testing.T, text string, want int) {
	t.Helper()
	row := jq.NewObj("verdict", "insufficient", "evidence", text)
	problems := crossRowProblems(evidence.IndexDiff(nil), "$.results[0]", row)
	if len(problems) != want {
		t.Fatalf("problems = %+v, want %d", problems, want)
	}
	if want == 0 {
		return
	}
	problem := problems[0]
	if problem.Path != "$.results[0].evidence" {
		t.Errorf("path = %q, want the evidence path", problem.Path)
	}
	if problem.Code != "out-of-range" {
		t.Errorf("code = %q, want out-of-range", problem.Code)
	}
	if problem.Message != "evidence must be a string of 10–500 characters" {
		t.Errorf("message = %q, want the 10-500 character bounds", problem.Message)
	}
}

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

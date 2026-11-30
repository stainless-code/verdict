package recordcore_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/testkit"
)

// locateDiff changes notes.txt in two hunks, NEW lines 1-24 and 40-42, with a
// gap between them. `retry the upload once` sits on lines 2 and 20, and the
// other file carries the one text notes.txt never does.
var locateDiff = "diff --git a/notes.txt b/notes.txt\n" +
	"--- a/notes.txt\n" +
	"+++ b/notes.txt\n" +
	"@@ -1,24 +1,24 @@\n" +
	" open the session\n" +
	" retry the upload once\n" +
	" read the manifest\n" +
	" verify the checksum(payload)\n" +
	"-drop the legacy cache entry\n" +
	"+store the fresh cache entry\n" +
	locateFiller(6, 17) +
	" begin the final pass\n" +
	" flush every pending write\n" +
	" retry the upload once\n" +
	locateFiller(21, 24) +
	"@@ -40,3 +40,3 @@\n" +
	" close the session cleanly\n" +
	"+report the final status\n" +
	" exit without an error\n" +
	"diff --git a/other.txt b/other.txt\n" +
	"--- a/other.txt\n" +
	"+++ b/other.txt\n" +
	"@@ -1 +1 @@\n" +
	"-before\n" +
	"+text only the other file carries\n"

// locateFiller renders the context lines from through to, each unique.
func locateFiller(from, to int) string {
	var sb strings.Builder
	for n := from; n <= to; n++ {
		fmt.Fprintf(&sb, " filler row number %d\n", n)
	}
	return sb.String()
}

// TestRecordEvidenceTextDiffersLocatesQuote proves a text-differs problem says
// where the quoted text sits on the cited side, and that saying so accepts
// nothing: the quote stays unverified under the same code and reason.
func TestRecordEvidenceTextDiffersLocatesQuote(t *testing.T) {
	const head = "finding 1 quote does not match full.diff at notes.txt:"
	const nowhere = " (text-differs) — quote matches no line in notes.txt"
	tests := []struct {
		name  string
		side  string
		quote string
		want  string
		line  int
	}{
		{
			name: "right text at a line seven too far", side: "RIGHT", line: 11,
			quote: "verify the checksum(payload)",
			want:  head + "11 (text-differs) — quote matches notes.txt:4, cited 11",
		},
		{
			name: "right text at a line too early", side: "RIGHT", line: 4,
			quote: "flush every pending write",
			want:  head + "4 (text-differs) — quote matches notes.txt:19, cited 4",
		},
		{
			name: "right text in another hunk", side: "RIGHT", line: 8,
			quote: "report the final status",
			want:  head + "8 (text-differs) — quote matches notes.txt:41, cited 8",
		},
		{
			name: "two matches name the earlier when it is nearer", side: "RIGHT", line: 8,
			quote: "retry the upload once",
			want:  head + "8 (text-differs) — quote matches notes.txt:2, cited 8 (nearest of 2 matches)",
		},
		{
			name: "two matches name the later when it is nearer", side: "RIGHT", line: 14,
			quote: "retry the upload once",
			want:  head + "14 (text-differs) — quote matches notes.txt:20, cited 14 (nearest of 2 matches)",
		},
		{
			name: "two equally near matches name the earlier", side: "RIGHT", line: 11,
			quote: "retry the upload once",
			want:  head + "11 (text-differs) — quote matches notes.txt:2, cited 11 (nearest of 2 matches)",
		},
		{
			name: "a multi-line quote is named by its first line", side: "RIGHT", line: 11,
			quote: `begin the final pass\nflush every pending write`,
			want:  head + "11 (text-differs) — quote matches notes.txt:18, cited 11",
		},
		{
			name: "a left citation searches the old side", side: "LEFT", line: 14,
			quote: "drop the legacy cache entry",
			want:  head + "14 (text-differs) — quote matches notes.txt:5, cited 14",
		},
		{
			name: "an unmatched quote", side: "RIGHT", line: 11,
			quote: "a line the diff never carried",
			want:  head + "11" + nowhere,
		},
		{
			name: "a stray trailing comma", side: "RIGHT", line: 11,
			quote: "verify the checksum(payload),",
			want:  head + "11" + nowhere,
		},
		{
			name: "one character off at the cited line", side: "RIGHT", line: 4,
			quote: "verify the checksum(payloaf)",
			want:  head + "4" + nowhere,
		},
		{
			name: "lines that are not contiguous", side: "RIGHT", line: 11,
			quote: `begin the final pass\nretry the upload once`,
			want:  head + "11" + nowhere,
		},
		{
			name: "lines that only join across hunks", side: "RIGHT", line: 11,
			quote: `filler row number 24\nclose the session cleanly`,
			want:  head + "11" + nowhere,
		},
		{
			name: "a right citation never reads the old side", side: "RIGHT", line: 41,
			quote: "drop the legacy cache entry",
			want:  head + "41" + nowhere,
		},
		{
			name: "a left citation never reads the new side", side: "LEFT", line: 14,
			quote: "store the fresh cache entry",
			want:  head + "14" + nowhere,
		},
		{
			name: "text only in another file", side: "RIGHT", line: 11,
			quote: "text only the other file carries",
			want:  head + "11" + nowhere,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finding := locateFinding(tc.line, tc.side, tc.quote)
			requireLocated(t, finding, "text-differs", "quote-mismatch", tc.want)
		})
	}
}

// TestRecordEvidenceUnplacedLineLocatesQuote proves a cited line outside every
// hunk gets the same ending under its own code and reason, and that a line
// nothing can search gets none.
func TestRecordEvidenceUnplacedLineLocatesQuote(t *testing.T) {
	const head = "finding 1 at notes.txt:"
	const refused = " cannot be checked from the bundle (line-not-in-bundle)"
	const nowhere = refused + " — quote matches no line in notes.txt"
	tests := []struct {
		name  string
		side  string
		quote string
		want  string
		line  int
	}{
		{
			name: "a line in the gap names the hunk that carries the quote", side: "RIGHT", line: 31,
			quote: "report the final status",
			want:  head + "31" + refused + " — quote matches notes.txt:41, cited 31",
		},
		{
			name: "a line past the file names the nearest of two", side: "RIGHT", line: 99,
			quote: "retry the upload once",
			want:  head + "99" + refused + " — quote matches notes.txt:20, cited 99 (nearest of 2 matches)",
		},
		{
			name: "a left citation searches the old side", side: "LEFT", line: 31,
			quote: "drop the legacy cache entry",
			want:  head + "31" + refused + " — quote matches notes.txt:5, cited 31",
		},
		{
			name: "an unmatched quote", side: "RIGHT", line: 31,
			quote: "a line the diff never carried",
			want:  head + "31" + nowhere,
		},
		{
			name: "lines that only join across hunks", side: "RIGHT", line: 31,
			quote: `filler row number 24\nclose the session cleanly`,
			want:  head + "31" + nowhere,
		},
		{
			name: "line zero is never searched", side: "RIGHT", line: 0,
			quote: "report the final status",
			want:  head + "0" + refused,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finding := locateFinding(tc.line, tc.side, tc.quote)
			requireLocated(t, finding, "line-not-in-bundle", "quote-not-checkable", tc.want)
		})
	}
}

// TestCheckBundleUnknownSideHasNoLocation proves a finding that wrote a side
// that is neither one is told nothing about where its quote sits: there is no
// cited side to search, and the matcher's default must not answer for it.
func TestCheckBundleUnknownSideHasNoLocation(t *testing.T) {
	tests := []struct {
		name string
		code string
		want string
		line int
	}{
		{
			name: "text differs", code: "quote-mismatch", line: 11,
			want: "finding 1 quote does not match full.diff at notes.txt:11 (text-differs)",
		},
		{
			name: "line outside every hunk", code: "quote-not-checkable", line: 31,
			want: "finding 1 at notes.txt:31 cannot be checked from the bundle (line-not-in-bundle)",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			finding := locateFinding(tc.line, "BOTH", "report the final status")
			dir := evidenceBundle(t, evidenceReview([]string{finding}, ""), nil)
			testkit.WriteFile(t, dir+"/full.diff", locateDiff)
			requireQuoteProblem(t, dir, tc.code, tc.want)
		})
	}
}

// locateFinding renders one important notes.txt finding; quote is a JSON string
// body.
func locateFinding(line int, side, quote string) string {
	return fmt.Sprintf(`{"path":"notes.txt","line":%d,"side":%q,"severity":"important",`+
		`"claim":"A defect the diff carries.","quote":"%s","confidence":"high","rigor":"pointed"}`,
		line, side, quote)
}

// requireLocated records finding over locateDiff and asserts its quote stays
// unverified for reason, said as want in the receipt and, under code, in the
// problem list.
func requireLocated(t *testing.T, finding, reason, code, want string) {
	t.Helper()
	dir := evidenceBundle(t, evidenceReview([]string{finding}, ""), nil)
	testkit.WriteFile(t, dir+"/full.diff", locateDiff)
	resp, ref := recordEvidence(t, true)
	if ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
	ev := evidenceOf(t, resp)
	requireQuote(t, ev, "unverified", reason)
	if len(ev.Gaps) == 0 || ev.Gaps[0] != want {
		t.Errorf("gaps = %q, want the first to be %q", ev.Gaps, want)
	}
	requireQuoteProblem(t, dir, code, want)
}

// requireQuoteProblem asserts the checker's first evidence problem, from the
// list the repair loop re-prompts with, carries code and says want.
func requireQuoteProblem(t *testing.T, dir, code, want string) {
	t.Helper()
	review, err := os.ReadFile(dir + "/review.json")
	if err != nil {
		t.Fatalf("read review.json: %v", err)
	}
	check, ref := recordcore.CheckBundle(dir, review)
	if ref != nil || check.Evidence == nil || len(check.Evidence.Problems) == 0 {
		t.Fatalf("check = %+v refusal %v, want evidence problems", check, ref)
	}
	if got := check.Evidence.Problems[0]; got.Code != code || got.Message != want {
		t.Errorf("problem = %+v, want a %s saying %q", got, code, want)
	}
}

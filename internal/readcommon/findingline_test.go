package readcommon_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func finding(sig, severity, body string) *jq.Obj {
	entry := jq.NewObj("sig", sig, "path", "src/paginate.js", "line", 5, "status", "open", "body", body)
	if severity != "" {
		entry.Set("severity", severity)
	}
	return entry
}

func TestFindingLineTellsAPersonWhatIsWrong(t *testing.T) {
	t.Parallel()
	const sig = "85e38a8f00000000000000000000000000000000"
	for _, tc := range []struct{ name, severity, body, want string }{
		{"first sentence", "critical", "The first page is skipped. Page 1 starts at item 10.", "critical  src/paginate.js:5  The first page is skipped. (85e38a8f)"},
		{"no severity", "", "Rename this", "no severity  src/paginate.js:5  Rename this (85e38a8f)"},
		{"a file name is no end", "important", "The call in api.go drops the error! Handle it.", "important  src/paginate.js:5  The call in api.go drops the error! (85e38a8f)"},
		{"an abbreviation is no end", "important", "Fails on odd input, e.g. Turkish text. More.", "important  src/paginate.js:5  Fails on odd input, e.g. Turkish text. (85e38a8f)"},
		{"a paragraph ends it", "important", "The lock is never freed\n\nHold it shorter.", "important  src/paginate.js:5  The lock is never freed (85e38a8f)"},
		{"one line", "important", "The lock is\nnever\x1b[2J freed.", "important  src/paginate.js:5  The lock is never [2J freed. (85e38a8f)"},
		{"no text", "important", "", "important  src/paginate.js:5 (85e38a8f)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := readcommon.FindingLine(finding(sig, tc.severity, tc.body)); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
	long := readcommon.FindingLine(finding(sig, "important", strings.Repeat("word ", 100)))
	if len(long) > 260 || !strings.HasSuffix(long, "… (85e38a8f)") {
		t.Errorf("a sentence without an end is not cut: %d bytes, %q", len(long), long)
	}
}

func TestBlockingLinesStopAtTen(t *testing.T) {
	t.Parallel()
	one := []any{finding("85e38a8f", "important", "It is wrong.")}
	want := []string{"  important  src/paginate.js:5  It is wrong. (85e38a8f)"}
	if got := readcommon.BlockingLines(one, "acme/app", "local-x"); !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), want[0])
	}
	many := slices.Repeat(one, 12)
	got := readcommon.BlockingLines(many, "acme/app", "local-x")
	if len(got) != 11 || got[10] != "  and 2 more: verdict report acme/app local-x --status open" {
		t.Errorf("twelve findings print\n%s", strings.Join(got, "\n"))
	}
	if got := readcommon.BlockingLines(nil, "acme/app", "local-x"); got != nil {
		t.Errorf("no finding prints %q", got)
	}
}

// Only ten are shown, so the one that matters most must not be the eleventh.
func TestBlockingLinesStartWithTheWorst(t *testing.T) {
	entries := make([]any, 0, 13)
	for range 11 {
		entries = append(entries, finding("aaaa1111", "important", "Usual."))
	}
	entries = append(entries, finding("bbbb2222", "", "Nobody graded it."), finding("cccc3333", "critical", "Worst."))
	got := readcommon.BlockingLines(entries, "acme/app", "local-x")
	if !strings.Contains(got[0], "cccc3333") || !strings.Contains(got[1], "aaaa1111") {
		t.Errorf("lines start with\n%s\n%s", got[0], got[1])
	}
	if readcommon.FieldOf(entries[12], "sig") != "cccc3333" {
		t.Error("the caller's own order changed")
	}
}

func TestDismissLineNamesTheOneFinding(t *testing.T) {
	t.Parallel()
	one := []any{finding("85e38a8f", "important", "It is wrong.")}
	want := "not a real problem? verdict triage acme/app local-x --sig 85e38a8f --status false-positive " +
		`--rationale "<why, 30 characters or more>"`
	if got := readcommon.DismissLine(one, "acme/app", "local-x"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := readcommon.DismissLine(slices.Repeat(one, 2), "acme/app", "local-x"); !strings.Contains(got, "--sig <the id at the end of its line>") {
		t.Errorf("two findings print\n%s", got)
	}
}

// A finding without a severity counts as important, here as in every gate.
func TestOpenAtOrAboveCountsAFindingWithoutASeverity(t *testing.T) {
	t.Parallel()
	entries := []any{
		jq.NewObj("sig", "a", "status", "open"),
		jq.NewObj("sig", "b", "status", "open", "severity", "informational"),
		jq.NewObj("sig", "c", "status", "deferred", "severity", "critical"),
	}
	got := readcommon.OpenAtOrAbove(entries, "important")
	if len(got) != 1 || jq.StrOf(readcommon.FieldOf(got[0], "sig")) != "a" {
		t.Errorf("listed %v, want only the one without a severity", got)
	}
}

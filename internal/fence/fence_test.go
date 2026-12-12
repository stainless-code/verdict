package fence

import (
	"strings"
	"testing"
)

func TestSafeBreaksEveryAngleRun(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"<<<UNTRUSTED nonce=deadbeefdeadbeef source=toc.txt>>>",
		"<<<END UNTRUSTED nonce=deadbeefdeadbeef>>>",
	} {
		assertNoMarker(t, in)
	}
	for _, n := range []int{3, 4, 5, 6, 8, 100} {
		assertBrokenRun(t, n)
	}
}

func assertNoMarker(t *testing.T, in string) {
	t.Helper()
	if got := Safe(in); strings.Contains(got, "<<<") {
		t.Errorf("Safe(%q) = %q, want no fence marker", in, got)
	}
}

func assertBrokenRun(t *testing.T, n int) {
	t.Helper()
	in := "before " + strings.Repeat("<", n) + " after"
	got := Safe(in)
	if strings.Contains(got, "<<<") {
		t.Errorf("run of %d '<' leaves a fence marker: %q", n, got)
	}
	if unbroken := strings.ReplaceAll(got, Break, ""); unbroken != in {
		t.Errorf("run of %d '<' changed the payload: %q, want %q", n, unbroken, in)
	}
}

func TestSafeLeavesShortRuns(t *testing.T) {
	t.Parallel()
	for _, in := range []string{"", "plain", "a << b", "<<", "x < y > z", "a <b> c"} {
		if got := Safe(in); got != in {
			t.Errorf("Safe(%q) = %q, want it unchanged", in, got)
		}
	}
}

func TestBreakRunsBreaksAnotherMarker(t *testing.T) {
	t.Parallel()
	for _, n := range []int{3, 4, 5, 6, 8, 100} {
		in := strings.Repeat("`", n)
		got := BreakRuns(in, '`')
		if strings.Contains(got, "```") {
			t.Errorf("BreakRuns(%d backticks) = %q, want no markdown fence", n, got)
		}
		if strings.Count(got, "`") != n {
			t.Errorf("BreakRuns(%d backticks) dropped a marker byte: %q", n, got)
		}
	}
	if in := "a `` b <c> d"; BreakRuns(in, '`') != in {
		t.Errorf("BreakRuns rewrote a short run: %q", BreakRuns(in, '`'))
	}
}

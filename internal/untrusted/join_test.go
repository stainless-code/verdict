package untrusted

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// This file reads a line the way CommonMark does as far as it matters here:
// backslash escapes and code spans, left to right. Every byte is then code, an
// escaped literal, or live Markdown. No parser dependency, and nothing taken
// from the sanitizers under test.
const (
	inCode  = 'c'
	escaped = 'e'
	live    = '.'
)

func readLine(s string) string {
	marks := []byte(strings.Repeat(string(live), len(s)))
	for i := 0; i < len(s); {
		end, mark := step(s, i)
		for ; i < end; i++ {
			marks[i] = mark
		}
	}
	return string(marks)
}

// step reads the next token of s from i: where it ends and what it is.
func step(s string, i int) (end int, mark byte) {
	const punctuation = "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
	if s[i] == '\\' && i+1 < len(s) && strings.IndexByte(punctuation, s[i+1]) >= 0 {
		return i + 2, escaped
	}
	n := ticksAt(s, i)
	if n == 0 {
		return i + 1, live
	}
	if closed := closerOf(s, i+n, n); closed >= 0 {
		return closed, inCode
	}
	return i + n, live
}

func ticksAt(s string, i int) int {
	n := 0
	for i+n < len(s) && s[i+n] == '`' {
		n++
	}
	return n
}

// closerOf is the end of the first run of exactly n backticks from i, else -1.
// A backslash does not escape inside a code span.
func closerOf(s string, i, n int) int {
	for i < len(s) {
		run := ticksAt(s, i)
		if run == n {
			return i + run
		}
		i += max(run, 1)
	}
	return -1
}

// liveText is s with every byte that is not live Markdown blanked.
func liveText(s string) string {
	marks := readLine(s)
	rest := []byte(s)
	for i := range rest {
		if marks[i] != live {
			rest[i] = 0
		}
	}
	return string(rest)
}

// evidenceLabel is a complete evidence reference label. CommonMark needs the
// closing bracket, so "[ev-1" alone is plain text.
var evidenceLabel = regexp.MustCompile(`\[ev-[0-9]+\]`)

// liveSyntax names the first live Markdown in s that untrusted text must never
// leave behind, or "". A live backtick counts: it can pair with a later one.
func liveSyntax(s string) string { return namedLive(liveText(s)) }

// namedLive names the first forbidden syntax of text that is all live.
func namedLive(text string) string {
	for _, bad := range []string{"`", "<", "](", "][", "]:", "!["} {
		if strings.Contains(text, bad) {
			return bad
		}
	}
	if label := evidenceLabel.FindString(text); label != "" {
		return label
	}
	if strings.HasPrefix(text, "@b") || strings.Contains(text, " @b") {
		return "@mention"
	}
	return ""
}

func fragmentKinds() []func(string) string {
	return []func(string) string{InlineProse, Paragraph, CodeSpan, LinkLabel}
}

// joinSeparators are the plain text the renderers put between two fragments.
func joinSeparators() []string {
	return []string{" ", " — ", ", ", " (", ") ", "** ", " quote): ", "; checks: "}
}

// checkJoin fails when a joined with b reads any differently from a and b
// apart, or leaves live syntax.
func checkJoin(t *testing.T, a, sep, b string) {
	t.Helper()
	joined := a + sep + b
	if got, want := readLine(joined), readLine(a)+readLine(sep)+readLine(b); got != want {
		t.Fatalf("%q reads %s, its parts read %s", joined, got, want)
	}
	if bad := liveSyntax(joined); bad != "" {
		t.Fatalf("%q leaves %q live", joined, bad)
	}
}

// TestJoinOracleReadsCommonMark pins the oracle on literals, so a property
// that passes is not one the oracle cannot fail.
func TestJoinOracleReadsCommonMark(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"a `b` c":    "..ccc..",
		"\\`b`":      "ee..",
		"``a`b``":    "ccccccc",
		"`` a ```":   "........",
		"`a\\` <i>":  "cccc....",
		"a\\`\\` `x": ".eeee...",
	} {
		if got := readLine(in); got != want {
			t.Errorf("readLine(%q) = %s, want %s", in, got, want)
		}
	}
	// The shape that once rendered an image: two fields sanitized apart.
	if got := liveSyntax("> a``.go:1 — \\`\\`\\` `` ![x](https://evil.test/x) ``"); got == "" {
		t.Error("the oracle passes an image outside code")
	}
	// An evidence label is live only when complete: a leaked one fails, a
	// label missing its closing bracket is plain text.
	if got := liveSyntax("see [ev-1] here"); got != "[ev-1]" {
		t.Errorf("liveSyntax(a complete label) = %q, want [ev-1]", got)
	}
	if got := liveSyntax("[ev-1 — "); got != "" {
		t.Errorf("liveSyntax(an incomplete label) = %q, want none", got)
	}
}

// hostileFragments is every sanitizer's output for each short hostile input,
// once each.
func hostileFragments() []string {
	atoms := []string{"`", "``", "```", "\\", " ", "a", "<img>", "![x](u)", "[ev-1]", "@bob"}
	inputs := append([]string{""}, atoms...)
	for _, first := range atoms {
		for _, second := range atoms {
			inputs = append(inputs, first+second)
		}
	}
	var fragments []string
	for _, in := range inputs {
		for _, sanitize := range fragmentKinds() {
			fragments = append(fragments, sanitize(in))
		}
	}
	slices.Sort(fragments)
	return slices.Compact(fragments)
}

// TestSanitizedFragmentsStaySafeJoined proves the join invariant over every
// pair of short hostile inputs, through every sanitizer.
func TestSanitizedFragmentsStaySafeJoined(t *testing.T) {
	t.Parallel()
	fragments := hostileFragments()
	for _, a := range fragments {
		for _, b := range fragments {
			checkJoin(t, a, " — ", b)
		}
		for _, sep := range joinSeparators() {
			checkJoin(t, a, sep, "``x <img>``")
			checkJoin(t, "``x <img>``", sep, a)
		}
	}
}

// FuzzSanitizedJoin searches for a pair of inputs that breaks the invariant.
func FuzzSanitizedJoin(f *testing.F) {
	f.Add("a``.go:1", "``` `` ![x](https://evil.test/x) ``", byte(0), byte(0), byte(1))
	f.Add("x\\", "`<img src=x>`", byte(0), byte(0), byte(4))
	f.Add("", "`` ![x](u) ``", byte(2), byte(0), byte(1))
	f.Add("[ev-1", "", byte(0), byte(0), byte(1))
	f.Fuzz(func(t *testing.T, a, b string, kindA, kindB, sep byte) {
		kinds, seps := fragmentKinds(), joinSeparators()
		checkJoin(t, kinds[int(kindA)%len(kinds)](a), seps[int(sep)%len(seps)],
			kinds[int(kindB)%len(kinds)](b))
	})
}

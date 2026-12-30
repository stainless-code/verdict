package codeplace

import (
	"maps"
	"strings"
	"testing"
)

// long tells more than the next few lines apart only by where it ends.
const long = code + code

const code = "a\nb\n\nclose()\nc\nd\nclose()\ne\nunique()\nf\n"

func TestFindFollowsLinesAndGuessesNever(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, from, to string
		first, last    int
		want           int
	}{
		{name: "the same file", from: code, to: code, first: 4, last: 4, want: 4},
		{name: "moved down", from: code, to: "x\ny\n" + code, first: 9, last: 9, want: 11},
		{name: "moved away from its neighbors", from: code, to: "unique()\n" + strings.Replace(code, "unique()\n", "", 1), first: 9, last: 9, want: 1},
		{name: "changed", from: code, to: strings.Replace(code, "unique()", "unique(1)", 1), first: 9, last: 9},
		{name: "deleted", from: code, to: strings.Replace(code, "unique()\n", "", 1), first: 9, last: 9},
		{name: "copied far away, the first one untouched", from: code + code, to: code + "x\ny\n" + code + "unique()\n", first: 9, last: 9, want: 9},
		{name: "a copy with the code above, and that changed here", from: code, to: "a\nb\n\nclose()\nc\nD\nclose()\nE\nunique()\n" + code, first: 9, last: 9, want: 18},
		{name: "the code above went to a copy, the code below stayed", from: code + "g\nh\n", to: strings.Replace(code, "\ne\n", "\nE\n", 1) + "g\nh\n" + "d\nclose()\ne\nunique()\n", first: 9, last: 9},
		{name: "one of two alike, edited far below", from: strings.Repeat(code, 2) + "z\n", to: strings.Repeat(code, 2) + "y\n", first: 9, last: 9, want: 9},
		{name: "one of two alike, edited far above", from: "z\n" + strings.Repeat(code, 2), to: "x\ny\n" + strings.Repeat(code, 2), first: 20, last: 20, want: 21},
		{name: "a long block copied below", from: long, to: long + "y\n" + long, first: 9, last: 9, want: 9},
		{name: "a long block copied above", from: long, to: long + "y\n" + long, first: 1, last: 1, want: 1},
		{name: "a copy put before the first one", from: "z\n" + long, to: "z\n" + long + long, first: 10, last: 10, want: 10},
		{name: "a copy put right before it", from: "a\nb\nc\nd\nx()\ne\n", to: "a\nb\nc\nd\na\nb\nc\nd\nx()\ne\nx()\ne\n", first: 5, last: 5, want: 11},
		{name: "one of two alike, both sides edited", from: "z\n" + strings.Repeat(code, 2) + "z\n", to: "y\n" + strings.Repeat(code, 3) + "y\n", first: 10, last: 10},
		{name: "a copy, the first one untouched", from: code + "g\nh\n", to: code + "g\nh\nunique()\n", first: 9, last: 9, want: 9},
		{name: "copied, and only the code below changed", from: code, to: strings.Replace(code, "f\n", "g\nunique()\n", 1), first: 9, last: 9, want: 9},
		{name: "one of two, moved with its neighbors", from: code, to: "x\n" + code, first: 7, last: 7, want: 8},
		{name: "one of two deleted, the other stays", from: code, to: strings.Replace(code, "b\n\nclose()\n", "b\n", 1), first: 4, last: 4},
		{name: "one of many, a line above them", from: strings.Repeat("x\n", 20), to: "y\n" + strings.Repeat("x\n", 20), first: 10, last: 10, want: 11},
		{name: "one of many, and one more", from: strings.Repeat("x\n", 20), to: strings.Repeat("x\n", 21), first: 10, last: 10, want: 10},
		{name: "a block", from: code, to: "x\n" + code, first: 7, last: 9, want: 10},
		{name: "a block with one line changed", from: code, to: strings.Replace(code, "e\n", "E\n", 1), first: 7, last: 9},
		{name: "other line endings", from: code, to: strings.ReplaceAll(code, "\n", "\r\n"), first: 9, last: 9, want: 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := findLater(t, tc.from, tc.to, tc.first, tc.last); got != tc.want {
				t.Errorf("found at %d, want %d", got, tc.want)
			}
		})
	}
}

// findLater is the line on which lines of one text are in a later one, or 0.
func findLater(t *testing.T, from, to string, first, last int) int {
	t.Helper()
	place, ok := At(Split(from, "v1"), first, last)
	if !ok {
		t.Fatal("the lines are not in the text they come from")
	}
	version := "v2"
	if from == to {
		version = "v1"
	}
	got, ok := place.Find(Split(to, version))
	if ok != (got.Line != 0) {
		t.Errorf("found = %v at %d", ok, got.Line)
	}
	return got.Line
}

// A diff shows some lines, so lines that look alone may not be.
func TestFindInADiffNeedsTheNeighbors(t *testing.T) {
	t.Parallel()
	place, _ := At(Split(code, "v1"), 9, 9)
	shown := Split("x\nunique()\ny\n", "v2")
	shown.Whole = false
	if _, ok := place.Find(shown); ok {
		t.Error("lines with other neighbors were taken for the same")
	}
	place, _ = At(Split(code, "v1"), 7, 7)
	same := Split(code, "v2")
	same.Whole = false
	if got, ok := place.Find(same); !ok || got.Alone {
		t.Errorf("place = %+v, %v, want it found and not called alone", got, ok)
	}
}

func TestAtNeedsEveryLine(t *testing.T) {
	t.Parallel()
	text := Split(code, "v1")
	for _, span := range [][2]int{{0, 1}, {3, 2}, {10, 11}, {99, 99}} {
		if _, ok := At(text, span[0], span[1]); ok {
			t.Errorf("lines %v have a place", span)
		}
	}
	lines := maps.Clone(text.Lines)
	if !text.Shows(lines) {
		t.Error("a text does not show its own lines")
	}
	lines[4] = "other"
	if text.Shows(lines) {
		t.Error("a text shows a line it does not hold")
	}
}

func TestQuotedNeedsTheOnlyOccurrence(t *testing.T) {
	t.Parallel()
	whole := Split("  "+code, "v1")
	shown := Split(code, "v1")
	shown.Whole = false
	for _, tc := range []struct {
		text  *Text
		quote string
		want  int
	}{
		{text: whole, quote: " unique() ", want: 9},
		{text: whole, quote: "a\nb", want: 2},
		{text: whole, quote: "close()"},
		{text: whole, quote: "elsewhere()"},
		{text: whole, quote: ""},
		{text: shown, quote: "unique()"},
	} {
		if got, ok := Quoted(tc.text, tc.quote); ok != (tc.want != 0) || got.Line != tc.want {
			t.Errorf("%q is at %d (%v), want %d", tc.quote, got.Line, ok, tc.want)
		}
	}
}

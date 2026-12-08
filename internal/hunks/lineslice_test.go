package hunks_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/hunks"
)

const sliceHeader = "diff --git a/f b/f\n--- a/f\n+++ b/f\n"

// Each case sets the cap to the exact byte count that forces the cut it
// proves, and spells the expected slices as literals: the line numbers in a
// rewritten header are what a finding anchors to.
func TestSliceSection(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		section string
		want    []hunks.LineSlice
		cap     int
	}{
		{
			name:    "whole hunks keep their headers",
			section: sliceHeader + "@@ -1 +1 @@\n-a\n+b\n@@ -9 +9 @@\n-c\n+d\n",
			cap:     len(sliceHeader) + 18,
			want: []hunks.LineSlice{
				{Text: sliceHeader + "@@ -1 +1 @@\n-a\n+b\n", Old: hunks.Span{Start: 1, End: 1}, New: hunks.Span{Start: 1, End: 1}},
				{Text: sliceHeader + "@@ -9 +9 @@\n-c\n+d\n", Old: hunks.Span{Start: 9, End: 9}, New: hunks.Span{Start: 9, End: 9}},
			},
		},
		{
			name:    "an added file splits on lines",
			section: sliceHeader + "@@ -0,0 +1,6 @@\n+1\n+2\n+3\n+4\n+5\n+6\n",
			cap:     len(sliceHeader) + 16 + 9,
			want: []hunks.LineSlice{
				{Text: sliceHeader + "@@ -0,0 +1,3 @@\n+1\n+2\n+3\n", New: hunks.Span{Start: 1, End: 3}},
				{Text: sliceHeader + "@@ -0,0 +4,3 @@\n+4\n+5\n+6\n", New: hunks.Span{Start: 4, End: 6}},
			},
		},
		{
			name:    "a deleted file splits on lines",
			section: sliceHeader + "@@ -1,4 +0,0 @@\n-1\n-2\n-3\n-4\n",
			cap:     len(sliceHeader) + 16 + 6,
			want: []hunks.LineSlice{
				{Text: sliceHeader + "@@ -1,2 +0,0 @@\n-1\n-2\n", Old: hunks.Span{Start: 1, End: 2}},
				{Text: sliceHeader + "@@ -3,2 +0,0 @@\n-3\n-4\n", Old: hunks.Span{Start: 3, End: 4}},
			},
		},
		{
			name:    "a trailing separator stays after the last hunk",
			section: sliceHeader + "@@ -1 +1 @@\n-a\n+b\n@@ -9 +9 @@\n-c\n+d\n\n",
			cap:     len(sliceHeader) + 19,
			want: []hunks.LineSlice{
				{Text: sliceHeader + "@@ -1 +1 @@\n-a\n+b\n", Old: hunks.Span{Start: 1, End: 1}, New: hunks.Span{Start: 1, End: 1}},
				{Text: sliceHeader + "@@ -9 +9 @@\n-c\n+d\n\n", Old: hunks.Span{Start: 9, End: 9}, New: hunks.Span{Start: 9, End: 9}},
			},
		},
		{
			name:    "a trailing separator stays after a cut hunk",
			section: sliceHeader + "@@ -0,0 +1,4 @@\n+1\n+2\n+3\n+4\n\n",
			cap:     len(sliceHeader) + 16 + 7,
			want: []hunks.LineSlice{
				{Text: sliceHeader + "@@ -0,0 +1,2 @@\n+1\n+2\n", New: hunks.Span{Start: 1, End: 2}},
				{Text: sliceHeader + "@@ -0,0 +3,2 @@\n+3\n+4\n\n", New: hunks.Span{Start: 3, End: 4}},
			},
		},
		{
			name:    "the marker stays with its line and the tail keeps a change",
			section: sliceHeader + "@@ -10,3 +10,3 @@ func f()\n a\n-b\n+B\n c\n\\ No newline at end of file\n",
			cap:     len(sliceHeader) + 27 + 35,
			want: []hunks.LineSlice{
				{
					Text: sliceHeader + "@@ -10,2 +10,1 @@ func f()\n a\n-b\n",
					Old:  hunks.Span{Start: 10, End: 11}, New: hunks.Span{Start: 10, End: 10},
				},
				{
					Text: sliceHeader + "@@ -12,1 +11,2 @@ func f()\n+B\n c\n\\ No newline at end of file\n",
					Old:  hunks.Span{Start: 12, End: 12}, New: hunks.Span{Start: 11, End: 12},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assertSlices(t, tt.section, tt.cap, tt.want)
		})
	}
}

func assertSlices(t *testing.T, section string, capBytes int, want []hunks.LineSlice) {
	t.Helper()
	got, err := hunks.SliceSection(section, int64(capBytes))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("slices = %#v\nwant %#v", got, want)
	}
}

func TestSliceSectionRefuses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, section, reason string
		cap                   int
	}{
		{"binary", "diff --git a/f b/f\nBinary files a/f and b/f differ\n", "it has no text hunks", 30},
		{
			"one wide line", sliceHeader + "@@ -0,0 +1 @@\n+" + strings.Repeat("x", 80) + "\n",
			"one of its lines is larger than the cap", 90,
		},
		{
			"headers fill the cap", sliceHeader + "@@ -0,0 +1 @@\n+a\n",
			"its file and hunk headers leave no room under the cap", len(sliceHeader),
		},
		{"short body", sliceHeader + "@@ -1,3 +1,3 @@\n a\n", "a hunk does not match its header", 50},
		{"long body", sliceHeader + "@@ -1 +1 @@\n a\n b\n", "a hunk does not match its header", 50},
		{"two trailing blanks", sliceHeader + "@@ -1 +1 @@\n a\n\n\n", "a hunk does not match its header", 50},
		{"combined header", sliceHeader + "@@@ -1 -1 +1 @@@\n  a\n", "it has no text hunks", 40},
		{"bad numbers", sliceHeader + "@@ -x +1 @@\n a\n", "a hunk does not match its header", 40},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := hunks.SliceSection(tt.section, int64(tt.cap))
			if err == nil || err.Error() != tt.reason {
				t.Errorf("got %d slices, err %v; want %q", len(got), err, tt.reason)
			}
		})
	}
}

// TestJoinTouching proves a hunk cut across two slices reads as one range
// again, for the sliced file only.
func TestJoinTouching(t *testing.T) {
	t.Parallel()
	rows := []hunks.Hunk{
		{File: "big", Side: "NEW", Start: 1, End: 3},
		{File: "other", Side: "NEW", Start: 1, End: 3},
		{File: "big", Side: "NEW", Start: 4, End: 6},
		{File: "other", Side: "NEW", Start: 4, End: 6},
		{File: "big", Side: "OLD", Start: 7, End: 8},
		{File: "big", Side: "NEW", Start: 8, End: 9},
	}
	want := []hunks.Hunk{
		{File: "big", Side: "NEW", Start: 1, End: 6},
		{File: "other", Side: "NEW", Start: 1, End: 3},
		{File: "other", Side: "NEW", Start: 4, End: 6},
		{File: "big", Side: "OLD", Start: 7, End: 8},
		{File: "big", Side: "NEW", Start: 8, End: 9},
	}
	if got := hunks.JoinTouching(rows, map[string]bool{"big": true}); !reflect.DeepEqual(got, want) {
		t.Errorf("joined = %v, want %v", got, want)
	}
}

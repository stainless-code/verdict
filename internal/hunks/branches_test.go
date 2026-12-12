package hunks_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/hunks"
)

func TestParseZeroCountSideSkipsRow(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/fresh.txt b/fresh.txt\n" +
		"new file mode 100644\n" +
		"--- /dev/null\n" +
		"+++ b/fresh.txt\n" +
		"@@ -0,0 +1,3 @@\n" +
		"+one\n+two\n+three\n"
	got := hunks.Parse(diff)
	want := []hunks.Hunk{{File: "fresh.txt", Side: "NEW", Start: 1, End: 3}}
	if len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("Parse(new file) = %+v; want %+v", got, want)
	}
}

func TestParseHeaderFieldGate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		line string
		want []hunks.Hunk
	}{
		{
			name: "three fields index both sides",
			line: "@@ -4,2 +7,3",
			want: []hunks.Hunk{
				{File: "x", Side: "OLD", Start: 4, End: 5},
				{File: "x", Side: "NEW", Start: 7, End: 9},
			},
		},
		{
			name: "two fields index nothing",
			line: "@@ -4,2",
			want: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertParseHunks(t, "diff --git a/x b/x\n"+tc.line+"\n-a\n+b\n", tc.want)
		})
	}
}

func assertParseHunks(t *testing.T, diff string, want []hunks.Hunk) {
	t.Helper()
	got := hunks.Parse(diff)
	if len(got) != len(want) {
		t.Fatalf("Parse = %+v; want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Parse[%d] = %+v; want %+v", i, got[i], want[i])
		}
	}
}

func TestParseSpanEndStaysExactBelowSaturation(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/x b/x\n@@ -1,2 +9223372036854775798,9 @@\n"
	got := hunks.Parse(diff)
	want := hunks.Hunk{File: "x", Side: "NEW", Start: 9223372036854775798, End: 9223372036854775806}
	if len(got) != 2 || got[1] != want {
		t.Fatalf("Parse = %+v; want the NEW row %+v", got, want)
	}
}

func TestFilesCountsCombinedDiffMarks(t *testing.T) {
	t.Parallel()
	diff := "diff --git a/m.txt b/m.txt\n" +
		"--- a/m.txt\n" +
		"+++ b/m.txt\n" +
		"@@@ -1,3 -1,3 +1,3 @@@\n" +
		"+merged\n"
	files := hunks.Files(diff)
	if len(files) != 1 {
		t.Fatalf("Files(combined) = %+v; want one section", files)
	}
	if files[0].HunkCount != 0 || files[0].HunkMarks != 1 {
		t.Errorf("counts = %d/%d; want 0 overview headers and 1 hunk mark",
			files[0].HunkCount, files[0].HunkMarks)
	}
	if len(files[0].Hunks) != 0 {
		t.Errorf("combined header produced rows %+v; want none", files[0].Hunks)
	}
}

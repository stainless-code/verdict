package recordcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
)

func anchorTestState() *state {
	return &state{}
}

func anchorComment(path, line, start, side string) *jq.Obj {
	m := jq.NewObj(fieldPath, path, fieldLine, line, "side", side, fieldBody, "note body here")
	if start != "" {
		m.Set(fieldStartLine, start)
	}
	return m
}

func TestAnchorPartitionKeepBias(t *testing.T) {
	t.Parallel()
	rows := []hunks.Hunk{{File: "notes.txt", Side: "NEW", Start: 1, End: 3}}
	tests := []anchorCase{
		{"inline", "notes.txt", "2", "RIGHT", true},
		{"unknown-path-moves", "missing.txt", "2", "RIGHT", false},
		{"outside-moves", "notes.txt", "99", "RIGHT", false},
		{"non-numeric-keeps", "notes.txt", "abc", "RIGHT", true},
		{"missing-line-keeps", "notes.txt", "", "RIGHT", true},
		{"left-without-old-moves", "notes.txt", "2", "LEFT", false},
		{"side-defaults-right", "notes.txt", "2", "", true},
		{"prefix-stripped", "a/notes.txt", "2", "RIGHT", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkAnchorPartition(t, rows, tc)
		})
	}
}

func checkAnchorPartition(t *testing.T, rows []hunks.Hunk, tc anchorCase) {
	t.Helper()
	st := anchorTestState()
	st.classifyComment(anchorComment(tc.path, tc.line, "", tc.side), rows)
	wantKept, wantMoved := 1, 0
	if !tc.kept {
		wantKept, wantMoved = 0, 1
	}
	if len(st.kept) != wantKept || len(st.moved) != wantMoved {
		t.Errorf("kept=%v: kept=%d moved=%d, want kept=%d moved=%d",
			tc.kept, len(st.kept), len(st.moved), wantKept, wantMoved)
	}
}

type anchorCase struct {
	name string
	path string
	line string
	side string
	kept bool
}

func TestBodyOnlyAnchorsMoveEveryFinding(t *testing.T) {
	t.Parallel()
	st := anchorTestState()
	st.bodyOnlyAnchors = true
	st.review = jq.NewObj("findings", []any{
		anchorComment("notes.txt", "2", "", "RIGHT"),
		anchorComment("missing.txt", "99", "", "RIGHT"),
	})
	st.validateAnchors()
	if len(st.kept) != 0 || len(st.moved) != 2 {
		t.Fatalf("body-only anchors: kept=%d moved=%d, want kept=0 moved=2", len(st.kept), len(st.moved))
	}
	for _, c := range st.moved {
		m, ok := c.(*jq.Obj)
		if !ok {
			t.Fatalf("moved finding = %T, want an object", c)
		}
		reason, _ := m.Get(fieldDropReason)
		if got := jq.StrOf(reason); !strings.Contains(got, "no-inline-anchors") {
			t.Errorf("drop reason = %q, want the published no-inline-anchors code", got)
		}
	}
}

func TestAnchorSwappedSpan(t *testing.T) {
	t.Parallel()
	rows := []hunks.Hunk{{File: "notes.txt", Side: "NEW", Start: 1, End: 3}}
	st := anchorTestState()
	c := anchorComment("notes.txt", "1", "3", "RIGHT")
	st.classifyComment(c, rows)
	if len(st.kept) != 1 || len(st.moved) != 0 {
		t.Errorf("swapped span 3-1 inside 1-3: kept=%d moved=%d", len(st.kept), len(st.moved))
	}
}

func TestAnchorOverflowKeepsWithWarning(t *testing.T) {
	t.Parallel()
	rows := []hunks.Hunk{{File: "notes.txt", Side: "NEW", Start: 1, End: 3}}
	for _, line := range []string{
		"99999999999999999999",
		"9223372036854775808",
		"-3",
		"+3",
	} {
		t.Run(line, func(t *testing.T) {
			t.Parallel()
			checkAnchorWarning(t, rows, line)
		})
	}
	t.Run("leading-zeros", func(t *testing.T) {
		t.Parallel()
		checkAnchorKept(t, rows, "002")
	})
}

func checkAnchorWarning(t *testing.T, rows []hunks.Hunk, line string) {
	t.Helper()
	st := anchorTestState()
	st.classifyComment(anchorComment("notes.txt", line, "", "RIGHT"), rows)
	if len(st.kept) != 1 || len(st.moved) != 0 {
		t.Fatalf("non-numeric anchor: kept=%d moved=%d", len(st.kept), len(st.moved))
	}
	want := "kept despite non-numeric anchor: notes.txt " + line + "-" + line
	if len(st.warnings) != 1 || st.warnings[0] != want {
		t.Fatalf("warnings = %q; want %q", st.warnings, want)
	}
}

func checkAnchorKept(t *testing.T, rows []hunks.Hunk, line string) {
	t.Helper()
	st := anchorTestState()
	st.classifyComment(anchorComment("notes.txt", line, "", "RIGHT"), rows)
	if len(st.kept) != 1 || len(st.moved) != 0 || len(st.warnings) != 0 {
		t.Fatalf("numeric anchor: kept=%d moved=%d warnings=%q", len(st.kept), len(st.moved), st.warnings)
	}
}

func TestAnchorLeftOldSide(t *testing.T) {
	t.Parallel()
	old := []hunks.Hunk{{File: "notes.txt", Side: "OLD", Start: 1, End: 3}}
	st := anchorTestState()
	st.classifyComment(anchorComment("notes.txt", "2", "", "LEFT"), old)
	if len(st.kept) != 1 || len(st.moved) != 0 {
		t.Errorf("LEFT inside OLD hunk: kept=%d moved=%d", len(st.kept), len(st.moved))
	}
	st2 := anchorTestState()
	st2.classifyComment(anchorComment("notes.txt", "2", "", "LEFT"), nil)
	if len(st2.kept) != 0 || len(st2.moved) != 1 {
		t.Errorf("LEFT with unknown path moves to the body: kept=%d moved=%d", len(st2.kept), len(st2.moved))
	}
}

func TestAnchorHunkIndexIsBuiltOncePerMerge(t *testing.T) {
	builds, build := 0, loadHunkRows
	t.Cleanup(func() { loadHunkRows = build })
	loadHunkRows = func(path string) []hunks.Hunk {
		builds++
		return build(path)
	}
	st := anchorTestState()
	st.anchorHunks = filepath.Join(t.TempDir(), "hunks.tsv")
	if err := os.WriteFile(st.anchorHunks, []byte("notes.txt\tNEW\t1\t9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st.review = jq.NewObj("findings", []any{
		anchorComment("notes.txt", "2", "", "RIGHT"),
		anchorComment("notes.txt", "3", "", "RIGHT"),
		anchorComment("notes.txt", "40", "", "RIGHT"),
	})
	st.validateAnchors()
	if builds != 1 {
		t.Errorf("the index was built %d times for three findings, want once", builds)
	}
	if len(st.kept) != 2 || len(st.moved) != 1 {
		t.Errorf("kept=%d moved=%d, want the two inside the snapshot's hunk kept", len(st.kept), len(st.moved))
	}
}

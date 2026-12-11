package readcommon_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

var rankBase = []string{
	`"kind":"inline"`, `"anchored":true`, `"inBounds":true`, `"line":1`,
}

const rankOpen = `"status":"open"`

func rankFinding(pairs ...string) string {
	return rankFindingWith(rankOpen, pairs...)
}

func rankFindingWith(status string, pairs ...string) string {
	fields := append(append([]string{}, rankBase...), status)
	fields = append(fields, pairs...)
	return "{" + strings.Join(fields, ",") + "}"
}

func rankDoc(entries ...string) string { return "[" + strings.Join(entries, ",") + "]" }

func assertRankOrder(t *testing.T, doc string, want []string) {
	t.Helper()
	ranked := readcommon.Rank(mustEntries(t, doc), readcommon.StatusAll, readcommon.KindAll)
	if got := rankSigs(ranked); !slices.Equal(got, want) {
		t.Fatalf("rank order = %v; want %v", got, want)
	}
}

func TestRankSeverityTiebreak(t *testing.T) {
	t.Parallel()
	assertRankOrder(t, rankDoc(
		rankFinding(`"sig":"b"`, `"path":"aaa.txt"`, `"severity":"informational"`, `"rigor":"walked"`),
		rankFinding(`"sig":"a"`, `"path":"zzz.txt"`, `"severity":"critical"`, `"rigor":"walked"`),
	), []string{"a", "b"})
}

func TestRankRigorTiebreak(t *testing.T) {
	t.Parallel()
	assertRankOrder(t, rankDoc(
		rankFinding(`"sig":"a"`, `"path":"aaa.txt"`, `"severity":"critical"`, `"rigor":"reproduced"`),
		rankFinding(`"sig":"b"`, `"path":"zzz.txt"`, `"severity":"critical"`, `"rigor":"bogus"`),
	), []string{"b", "a"})
}

func TestRankRigorMissingReadsSaid(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, missing string }{
		{"null rigor", `"rigor":null`},
		{"false rigor", `"rigor":false`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRankOrder(t, rankDoc(
				rankFinding(`"sig":"a"`, `"path":"zzz.txt"`, `"severity":"critical"`, tc.missing),
				rankFinding(`"sig":"b"`, `"path":"aaa.txt"`, `"severity":"critical"`, `"rigor":"said"`),
			), []string{"b", "a"})
		})
	}
}

func TestRankPathNullAndFalseReadEmpty(t *testing.T) {
	t.Parallel()
	assertRankOrder(t, rankDoc(
		rankFinding(`"sig":"z"`, `"path":null`, `"severity":"critical"`, `"rigor":"walked"`),
		rankFinding(`"sig":"a"`, `"path":""`, `"severity":"critical"`, `"rigor":"walked"`),
		rankFinding(`"sig":"y"`, `"path":false`, `"severity":"critical"`, `"rigor":"walked"`),
	), []string{"a", "y", "z"})
}

func TestRankCountsPinBothDirections(t *testing.T) {
	t.Parallel()
	entries := mustEntries(t, rankDoc(
		rankFinding(`"sig":"a"`, `"path":"a.txt"`, `"severity":"critical"`, `"rigor":"walked"`),
		rankFinding(`"sig":"b"`, `"path":"b.txt"`, `"severity":"critical"`, `"rigor":"walked"`),
		rankFindingWith(`"status":"deferred"`,
			`"sig":"c"`, `"path":"c.txt"`, `"severity":"critical"`, `"rigor":"walked"`),
	))
	if got := readcommon.CountOpen(entries); got != 2 {
		t.Errorf("CountOpen = %d; want 2", got)
	}
	ranked := readcommon.Rank(entries, readcommon.StatusAll, readcommon.KindAll)
	if got := readcommon.CountStatus(ranked, readcommon.StatusOpen); got != 2 {
		t.Errorf("CountStatus(open) = %d; want 2", got)
	}
	if got := readcommon.CountStatus(ranked, "deferred"); got != 1 {
		t.Errorf("CountStatus(deferred) = %d; want 1", got)
	}
}

func TestRankLowerKeysBeatSigAndPath(t *testing.T) {
	t.Parallel()
	pair := func(winner, loser string) string {
		return rankDoc(loser, winner)
	}
	tests := []struct {
		name string
		doc  string
	}{
		{"anchored", pair(
			`{"kind":"inline","status":"open","severity":"critical","rigor":"walked","anchored":true,"inBounds":true,"line":1,"path":"zzz.txt","sig":"z"}`,
			`{"kind":"inline","status":"open","severity":"critical","rigor":"walked","anchored":false,"inBounds":true,"line":1,"path":"aaa.txt","sig":"a"}`,
		)},
		{"inBounds", pair(
			`{"kind":"inline","status":"open","severity":"critical","rigor":"walked","anchored":true,"inBounds":true,"line":1,"path":"zzz.txt","sig":"z"}`,
			`{"kind":"inline","status":"open","severity":"critical","rigor":"walked","anchored":true,"inBounds":false,"line":1,"path":"aaa.txt","sig":"a"}`,
		)},
		{"line", pair(
			`{"kind":"inline","status":"open","severity":"critical","rigor":"walked","anchored":true,"inBounds":true,"line":2,"path":"same.txt","sig":"z"}`,
			`{"kind":"inline","status":"open","severity":"critical","rigor":"walked","anchored":true,"inBounds":true,"line":10,"path":"same.txt","sig":"a"}`,
		)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRankOrder(t, tc.doc, []string{"z", "a"})
		})
	}
}

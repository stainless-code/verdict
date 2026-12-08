package verifycore

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

func rows(group, status string, from, n int) []core.VerifyRun {
	out := make([]core.VerifyRun, 0, n)
	for i := range n {
		out = append(out, core.VerifyRun{
			At: strconv.Itoa(from + i), Group: group, Command: "true", Tree: "t", Status: status,
		})
	}
	return out
}

func ats(runs []core.VerifyRun) []string {
	out := make([]string, 0, len(runs))
	for i := range runs {
		out = append(out, runs[i].At)
	}
	return out
}

func span(from, to int) []string {
	var out []string
	for i := from; i <= to; i++ {
		out = append(out, strconv.Itoa(i))
	}
	return out
}

// TestCapHistory pins what the cap drops: the oldest runs of the check that is
// over, counted, never a check's newest executed run — the one --rerun replays
// — however many stale rows follow it, and never another check's rows.
func TestCapHistory(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runs    []core.VerifyRun
		want    []string
		dropped int
	}{
		{
			name: "oldest-go", runs: rows("", "fresh-pass", 1, 23),
			want: span(4, 23), dropped: 3,
		},
		{
			name: "replayed-run-stays", runs: slices.Concat(rows("", "fail", 1, 1), rows("", "stale", 2, 25)),
			want: slices.Concat([]string{"1"}, span(8, 26)), dropped: 6,
		},
		{
			name: "per-check", runs: slices.Concat(rows("g", "fresh-pass", 1, 1), rows("", "fresh-pass", 2, 21)),
			want: slices.Concat([]string{"1"}, span(3, 22)), dropped: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) { requireCapped(t, tc.runs, tc.want, tc.dropped) })
	}
}

// requireCapped caps a history that has already dropped two rows.
func requireCapped(t *testing.T, runs []core.VerifyRun, want []string, wantDropped int) {
	t.Helper()
	h := core.VerifyHistory{SchemaVersion: historySchema, Dropped: 2, Runs: runs}
	_, dropped, problem := capHistory(&h)
	if got := ats(h.Runs); problem != "" || !slices.Equal(got, want) || dropped != wantDropped || h.Dropped != wantDropped+2 {
		t.Errorf("kept %q, dropped %d (in all %d) %s; want %q, %d", got, dropped, h.Dropped, problem, want, wantDropped)
	}
}

// TestCapHistoryStaysReadable: long commands drop older rows until the file is
// one verify can read back.
func TestCapHistoryStaysReadable(t *testing.T) {
	runs := rows("", "fresh-pass", 1, 15)
	for i := range runs {
		runs[i].Command = strings.Repeat("x", 100<<10)
	}
	h := core.VerifyHistory{SchemaVersion: historySchema, Runs: runs}
	raw, dropped, problem := capHistory(&h)
	if problem != "" {
		t.Fatal(problem)
	}
	if len(raw) > 1<<20 || dropped != 5 || !slices.Equal(ats(h.Runs), span(6, 15)) {
		t.Errorf("%d bytes, dropped %d, kept %q", len(raw), dropped, ats(h.Runs))
	}
}

// TestNarrowNeverWidens: what the base controls allow now but the recorded run
// did not have is withheld, and said.
func TestNarrowNeverWidens(t *testing.T) {
	st := &state{req: &Request{}}
	recorded := &core.VerifyRun{EnvAllowlist: []string{"KEPT", "GONE"}, Shared: []string{"node_modules"}}
	env, share := st.narrow(recorded, []string{"ADDED", "KEPT"}, []string{"node_modules", ".venv"})
	if !slices.Equal(env, []string{"KEPT"}) || !slices.Equal(share, []string{"node_modules"}) {
		t.Fatalf("env %q share %q, want only what the record had", env, share)
	}
	want := []string{
		"env ADDED is allowed now but was not passed then, so it is withheld",
		"env GONE was passed then and is not now (to record a run that passes it, " +
			"run verdict verify --env-allowlist GONE without --rerun)",
		"verify.share lists .venv now but the recorded run did not share it, so it is withheld",
	}
	if !slices.Equal(st.differs, want) {
		t.Errorf("differs = %q, want %q", st.differs, want)
	}
}

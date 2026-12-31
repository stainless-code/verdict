package spend

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// taken writes the bundle's files, takes the bundle over into the month and
// returns the month's sum.
func taken(t *testing.T, base, bundle string, files map[string]string) RepositorySum {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(bundle, name)
		if err := errors.Join(os.MkdirAll(bundle, 0o700), os.WriteFile(path, []byte(body), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	rows, bad := BundleReceipts(bundle, "2026-12", "r")
	if len(bad) > 0 {
		t.Fatal(bad)
	}
	if err := AddToMonth(base, "2026-12", rows); err != nil {
		t.Fatal(err)
	}
	total, _ := SumMonth(readBack(t, base), Asking{})
	return total
}

const (
	openRun    = `[{"at":"2026-12-03T10:00:00Z","scope":"invocation","invocation_id":"i1","execution_id":"e1","projected_usd":null}]`
	settledRun = `[{"at":"2026-12-03T10:00:00Z","scope":"invocation","invocation_id":"i1","execution_id":"e1","projected_usd":0.75,"priced_by":"measured"}]`
	agentsWord = `{"at":"2026-12-03T10:05:00Z","execution_id":"e1","est_usd":0.5}`
)

// What the agent says of its run counts until the run is measured, and must
// not stay beside the measured cost then.
func TestARunIsNotCountedTwiceWhenItIsMeasuredLater(t *testing.T) {
	t.Parallel()
	base, bundle := t.TempDir(), filepath.Join(t.TempDir(), "7")
	if got := taken(t, base, bundle, map[string]string{LedgerFile: openRun}); got.Unknown != 1 || got.USD != "0" {
		t.Errorf("a run that is open = %+v", got)
	}
	if got := taken(t, base, bundle, map[string]string{costFile: agentsWord}); got.USD != "0.5" || got.Known+got.Unknown != 1 {
		t.Errorf("with the agent's own word = %+v, want $0.5 for one run", got)
	}
	if got := taken(t, base, bundle, map[string]string{LedgerFile: settledRun}); got.USD != "0.75" || got.Known != 1 || got.Unknown != 0 {
		t.Errorf("measured = %+v, want $0.75 for one run", got)
	}
}

// Chunks are reviewed side by side, so two of them can end in the same second.
func TestRecordsOfTheSameSecondAreAllCounted(t *testing.T) {
	t.Parallel()
	const at = `"at":"2026-12-03T10:05:00Z"`
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"in two files": {map[string]string{
			"chunks/chunk-a.cost.json": `{` + at + `,"est_usd":2}`, "chunks/chunk-b.cost.json": `{` + at + `,"est_usd":3}`,
		}, "5"},
		"in one file": {map[string]string{costFile: `[{` + at + `,"est_usd":2},{` + at + `,"est_usd":3}]`}, "5"},
	} {
		base, bundle := t.TempDir(), filepath.Join(t.TempDir(), "7")
		if err := os.MkdirAll(filepath.Join(bundle, "chunks"), 0o700); err != nil {
			t.Fatal(err)
		}
		taken(t, base, bundle, tc.files)
		if got := taken(t, base, bundle, nil); got.USD != tc.want || got.Known != 2 {
			t.Errorf("%s, taken over twice: %+v, want $%s for two records", name, got, tc.want)
		}
	}
}

func TestSpendOutlivesItsBundle(t *testing.T) {
	t.Parallel()
	base, bundle := t.TempDir(), filepath.Join(t.TempDir(), "7")
	taken(t, base, bundle, map[string]string{LedgerFile: settledRun})
	if err := os.RemoveAll(bundle); err != nil {
		t.Fatal(err)
	}
	next := `[{"at":"2026-12-04T10:00:00Z","scope":"invocation","invocation_id":"i2","execution_id":"e2","projected_usd":0.25,"priced_by":"measured"}]`
	if got := taken(t, base, bundle, map[string]string{LedgerFile: next}); got.USD != "1" || got.Known != 2 {
		t.Errorf("after the bundle was deleted and made again = %+v, want $1 for two runs", got)
	}
}

// The month's file and today's count of one checkout follow the same rules.
func TestTheMonthCountsWhatTheCheckoutCounts(t *testing.T) {
	t.Parallel()
	for name, files := range map[string]map[string]string{
		"an agent's own word": {costFile: `[{"at":"2026-12-03T10:05:00Z","est_usd":0.5},{"at":"2026-12-03T10:06:00Z","est_usd":null}]`},
		"a run twice":         {LedgerFile: settledRun[:len(settledRun)-1] + "," + settledRun[1:]},
		"another month":       {LedgerFile: `[{"at":"2026-11-30T10:00:00Z","invocation_id":"i1","projected_usd":3,"priced_by":"measured"}]`},
		"a part":              {LedgerFile: `[{"at":"2026-12-03T10:00:00Z","invocation_id":"i1","projected_usd":null,"measured_at_least_usd":0.2}]`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireSameSum(t, files)
		})
	}
}

func requireSameSum(t *testing.T, files map[string]string) {
	t.Helper()
	state := t.TempDir()
	got := taken(t, t.TempDir(), filepath.Join(state, "7"), files)
	want := AggregateMTD(state, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	if want.KnownUSD == "" {
		want.KnownUSD = "0"
	}
	if got.USD != want.KnownUSD || got.Known != want.KnownCount || got.Unknown != want.UnknownCount {
		t.Errorf("month = %+v, checkout = %+v", got, want)
	}
}

package spend_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/spend"
)

const soloAt = "2026-11-24T10:00:00Z"

// soloRow is the receipt of a run with one finder, settled as fields say.
func soloRow(at, id, fields string) string {
	return `{"at":"` + at + `","execution_id":"run-` + id + `","scope":"invocation","invocation_id":"run-` + id + `@1",` +
		`"topology":{"finders":1},` + fields + `}`
}

const (
	soloMeasured = `"projected_usd":0.1,"priced_by":"measured"`
	soloPart     = `"projected_usd":null,"measured_at_least_usd":0.1`
	soloUnknown  = `"projected_usd":null`
)

// TestOneRunCountsOnce prices a run with one finder that is known twice: from
// its receipt, and from a cost.json its agent or a person wrote.
func TestOneRunCountsOnce(t *testing.T) {
	t.Parallel()
	const during, before = 5 * time.Minute, -time.Hour
	for name, tc := range map[string]struct {
		ledger, cost string
		usd          string
		written      time.Duration
		known        int
		unknown      int
	}{
		"a later record that says more": {
			ledger: soloMeasured, cost: `{"at":"2026-11-24T12:00:00Z","est_usd":5}`, written: 2 * time.Hour, usd: "5", known: 1,
		},
		"a later record that says less": {
			ledger: soloMeasured, cost: `{"at":"2026-11-24T10:04:00Z","est_usd":0.02}`, written: during, usd: "0.1", known: 1,
		},
		"written during the run with an earlier time": {
			ledger: soloMeasured, cost: `{"at":"2026-11-24T00:00:00Z","est_usd":3}`, written: during, usd: "3", known: 1,
		},
		"written during the run under the fetch's execution": {
			ledger: soloMeasured, cost: `{"at":"2026-11-24T10:04:00Z","execution_id":"captured","est_usd":3}`, written: during, usd: "3", known: 1,
		},
		"a run of its own before this one": {
			ledger: soloMeasured, cost: `{"at":"2026-11-24T08:00:00Z","est_usd":3}`, written: before, usd: "3.1", known: 2,
		},
		"a part known, and the whole from the agent": {
			ledger: soloPart, cost: `{"at":"2026-11-24T10:04:00Z","est_usd":3}`, written: during, usd: "3", known: 1,
		},
		"a part known that is more than the agent says": {
			ledger: soloPart, cost: `{"at":"2026-11-24T10:04:00Z","est_usd":0.02}`, written: during, usd: "0.1", unknown: 1,
		},
		"only the agent knows, with an earlier time": {
			ledger: soloUnknown, cost: `{"at":"2026-11-24T00:00:00Z","est_usd":3}`, written: during, usd: "3", known: 1,
		},
		"nobody knows": {
			ledger: soloUnknown, cost: `{"at":"2026-11-24T10:04:00Z","est_usd":null}`, written: during, unknown: 1,
		},
		"a record without a readable time": {
			ledger: soloMeasured, cost: `{"at":"yesterday","est_usd":3}`, written: during, usd: "3", known: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeReceipts(t, dir, map[string]string{"budget.json": "[" + soloRow(soloAt, "a", tc.ledger) + "]", "cost.json": tc.cost})
			writtenAt(t, dir, tc.written)
			total := spend.BundleTotal(dir)
			if total.KnownUSD != tc.usd || total.KnownCount != tc.known || total.UnknownCount != tc.unknown {
				t.Errorf("total = %+v, want %q from %d known and %d unknown", total, tc.usd, tc.known, tc.unknown)
			}
		})
	}
}

// TestTheRecordBelongsToTheLastRun has two runs in one bundle, whose agent
// replaced cost.json each time.
func TestTheRecordBelongsToTheLastRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeReceipts(t, dir, map[string]string{
		"budget.json": "[" + soloRow(soloAt, "a", `"projected_usd":2,"priced_by":"measured"`) + "," +
			soloRow("2026-11-24T11:00:00Z", "b", soloMeasured) + "]",
		"cost.json": `{"at":"2026-11-24T10:30:00Z","est_usd":1}`,
	})
	writtenAt(t, dir, 65*time.Minute)
	if total := spend.BundleTotal(dir); total.KnownUSD != "3" || total.KnownCount != 2 {
		t.Errorf("total = %+v, want 2 for the first run and 1 for the second", total)
	}
}

// TestTheHistoryOfARunIsWhatItCost is the sample fetch estimates from.
func TestTheHistoryOfARunIsWhatItCost(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeReceipts(t, dir, map[string]string{
		"budget.json": "[" + soloRow(soloAt, "a", soloPart) + "]",
		"cost.json":   `{"at":"2026-11-24T00:00:00Z","est_usd":3}`,
	})
	writtenAt(t, dir, 5*time.Minute)
	runs := spend.InvocationRuns(dir)
	if len(runs) != 1 || !runs[0].Complete || spend.FormatRat(runs[0].USD) != "3" {
		t.Errorf("runs = %+v, want one complete run at 3", runs)
	}
	if !spend.InvocationOwner(dir)("", "2026-11-24T00:00:00Z") {
		t.Error("the record is sampled beside the run it belongs to")
	}
}

// TestARecordOfAnotherMonthKeepsItsOwnCost has a cost.json written this month
// beside the receipt of last month: joined, neither month would show it.
func TestARecordOfAnotherMonthKeepsItsOwnCost(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	dir := filepath.Join(state, "7")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const later = 8 * 24 * time.Hour
	writeReceipts(t, dir, map[string]string{
		"budget.json": "[" + soloRow(soloAt, "a", soloMeasured) + "]",
		"cost.json":   `{"at":"2026-12-02T10:00:00Z","est_usd":5}`,
	})
	writtenAt(t, dir, later)
	november := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for month, want := range map[time.Time]string{november: "0.1", november.Add(later): "5"} {
		if got := spend.AggregateMTD(state, month); got.KnownUSD != want || got.KnownCount != 1 {
			t.Errorf("%s = %+v, want %s from one record", month.Format("2006-01"), got, want)
		}
	}
}

func writtenAt(t *testing.T, dir string, after time.Duration) {
	t.Helper()
	start, err := time.Parse(time.RFC3339, soloAt)
	if err != nil {
		t.Fatal(err)
	}
	when := start.Add(after)
	if err := os.Chtimes(filepath.Join(dir, "cost.json"), when, when); err != nil {
		t.Fatal(err)
	}
}

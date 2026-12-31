package spend

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func addTo(t *testing.T, base string, entries ...Entry) {
	t.Helper()
	if err := AddToMonth(base, "2026-12", entries); err != nil {
		t.Fatal(err)
	}
}

func readBack(t *testing.T, base string) []Entry {
	t.Helper()
	entries, err := ReadMonth(base, "2026-12")
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// A receipt is taken over again with each run, and one that was open when it
// was taken over is settled later.
func TestAMonthHoldsEachReceiptOnce(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	if got := readBack(t, base); got != nil {
		t.Fatalf("a month without a file = %v", got)
	}
	open := Entry{ID: "a", At: "2026-12-01T10:00:00Z", Repository: "github.com/acme/app"}
	other := Entry{ID: "b", At: "2026-12-01T11:00:00Z", Repository: "github.com/acme/site", USD: "0.1"}
	addTo(t, base, open, other)
	settled := open
	settled.USD = "1.25"
	addTo(t, base, settled)
	addTo(t, base, settled, other)
	if got, want := readBack(t, base), []Entry{settled, other}; !reflect.DeepEqual(got, want) {
		t.Errorf("month = %v, want %v", got, want)
	}
}

func TestAnOpenReceiptDoesNotReplaceASettledOne(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	settled := Entry{ID: "a", At: "2026-12-01T10:00:00Z", Repository: "r", USD: "2"}
	addTo(t, base, settled)
	addTo(t, base, Entry{ID: "a", At: "2026-12-01T10:00:00Z", Repository: "r"})
	if got := readBack(t, base); len(got) != 1 || got[0] != settled {
		t.Errorf("month = %v, want the settled receipt", got)
	}
}

func TestADamagedMonthIsNoEmptyOne(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"not JSON": "{\"id\":\n", "no id": "{\"at\":\"2026-12-01T10:00:00Z\"}\n", "a bad amount": "{\"id\":\"a\",\"usd\":-1}\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			requireDamageIsNamed(t, body)
		})
	}
}

func requireDamageIsNamed(t *testing.T, body string) {
	t.Helper()
	base := t.TempDir()
	path := MonthFile(base, "2026-12")
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o600)); err != nil {
		t.Fatal(err)
	}
	_, readErr := ReadMonth(base, "2026-12")
	addErr := AddToMonth(base, "2026-12", []Entry{{ID: "b"}})
	if readErr == nil || addErr == nil || !strings.Contains(readErr.Error(), "2026-12.jsonl") {
		t.Errorf("read %v, add %v; want errors that name the file", readErr, addErr)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != body {
		t.Errorf("the damaged file was changed: %q, %v", raw, err)
	}
}

func TestAMonthIsSummedPerRepository(t *testing.T) {
	t.Parallel()
	total, repositories := SumMonth([]Entry{
		{ID: "a", Repository: "small", USD: "0.1"},
		{ID: "b", Repository: "big", USD: "3"},
		{ID: "c", Repository: "small", USD: "0.2"},
		{ID: "d", Repository: "big", AtLeast: "0.5"},
		{ID: "e", Repository: "open"},
	}, Asking{})
	if want := (RepositorySum{USD: "3.8", Known: 3, Unknown: 2}); total != want {
		t.Errorf("total = %+v, want %+v", total, want)
	}
	want := []RepositorySum{
		{Repository: "big", USD: "3.5", Known: 1, Unknown: 1},
		{Repository: "small", USD: "0.3", Known: 2},
		{Repository: "open", USD: "0", Unknown: 1},
	}
	if !reflect.DeepEqual(repositories, want) {
		t.Errorf("repositories = %+v, want the biggest first: %+v", repositories, want)
	}
}

// Two runs that start together: the second must see what the first will likely
// cost, until the first is settled or cannot be running any more.
func TestARunningReviewReservesItsCost(t *testing.T) {
	t.Parallel()
	base, now := t.TempDir(), time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	const id = "invocation:i1"
	pending := Entry{ID: id, At: "2026-12-03T10:00:00Z", Repository: "r"}
	held := pending
	held.Reserved, held.Until = "2", "2026-12-03T10:30:00Z"
	addTo(t, base, held)
	addTo(t, base, pending) // taken over again from its bundle, which knows of no reservation
	for name, tc := range map[string]struct {
		at   time.Time
		own  string
		want string
	}{
		"for another run":     {now, "", "2"},
		"for itself":          {now, id, "0"},
		"after it could last": {now.Add(time.Hour), "", "0"},
	} {
		if total, _ := SumMonth(readBack(t, base), Asking{Own: tc.own, At: tc.at}); total.USD != tc.want || total.Unknown != 1 {
			t.Errorf("%s: %+v, want $%s", name, total, tc.want)
		}
	}
	settled := pending
	settled.USD = "0.5"
	addTo(t, base, settled)
	if total, _ := SumMonth(readBack(t, base), Asking{At: now}); total.USD != "0.5" || total.Unknown != 0 {
		t.Errorf("settled: %+v, want what it cost only", total)
	}
}

func TestTheUsualCostIsTheMedianOfTheRepository(t *testing.T) {
	t.Parallel()
	entries := []Entry{
		{ID: "a", Repository: "r", USD: "1"},
		{ID: "b", Repository: "r", USD: "9"},
		{ID: "c", Repository: "r", USD: "2"},
		{ID: "d", Repository: "other", USD: "50"},
		{ID: "e", Repository: "r"},
	}
	if got := UsualCost(entries, "r"); got != "2" {
		t.Errorf("usual cost = %q, want 2", got)
	}
	if got := UsualCost(entries, "new"); got != "" {
		t.Errorf("usual cost of a new repository = %q, want none", got)
	}
}

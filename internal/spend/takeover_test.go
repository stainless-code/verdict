package spend

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const secondRun = `[{"at":"2026-12-04T10:00:00Z","scope":"invocation","invocation_id":"i2","execution_id":"e2","projected_usd":0.25,"priced_by":"measured"}]`

func stateWith(t *testing.T, ledger string) string {
	t.Helper()
	state := t.TempDir()
	err := errors.Join(os.MkdirAll(filepath.Join(state, "7"), 0o700),
		os.WriteFile(filepath.Join(state, "7", LedgerFile), []byte(ledger), 0o600))
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func takeOver(t *testing.T, base string, states ...string) string {
	t.Helper()
	earlier, bad, err := TakeOver(base, "2026-12", "r", states)
	if err != nil || len(bad) > 0 {
		t.Fatal(err, bad)
	}
	return earlier
}

// The first run after the update finds what the worktrees of the repository
// have recorded this month, and says so once.
func TestEveryWorktreeIsTakenOverAndToldOfOnce(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	main, linked := stateWith(t, settledRun), stateWith(t, secondRun)
	if got := takeOver(t, base, main, linked, filepath.Join(t.TempDir(), "never reviewed")); got != "1" {
		t.Errorf("earlier spend = %q, want 1", got)
	}
	if got := takeOver(t, base, main, linked); got != "" {
		t.Errorf("told again: %q", got)
	}
	if total, _ := SumMonth(readBack(t, base), Asking{}); total.USD != "1" || total.Known != 2 {
		t.Errorf("month = %+v, want $1 for two runs", total)
	}
}

// A repository without spend this month is known from then on too, so its first
// run is not taken for an earlier one the next time.
func TestTheFirstRunOfAMonthIsNoEarlierOne(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	if got := takeOver(t, base, t.TempDir()); got != "" {
		t.Errorf("earlier spend = %q in a repository without any", got)
	}
	if got := takeOver(t, base, stateWith(t, settledRun)); got != "" {
		t.Errorf("earlier spend = %q, but it was spent after verdict knew the repository", got)
	}
}

func TestAReceiptNobodyCanReadIsNamed(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	_, bad, err := TakeOver(base, "2026-12", "r", []string{stateWith(t, settledRun), stateWith(t, "{")})
	if err != nil || len(bad) != 1 || !strings.Contains(bad[0].Error(), LedgerFile) {
		t.Errorf("unreadable = %v, %v; want the one damaged ledger", bad, err)
	}
}

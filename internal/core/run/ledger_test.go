package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/spend"
)

// TestMonthlyCapRefusesAnUnreadableReceiptDespiteConsent proves a ceiling is
// never enforced over a scan that could not count a receipt, whichever bundle
// holds it: consent approves spend over a limit, not spend nobody can read.
func TestMonthlyCapRefusesAnUnreadableReceiptDespiteConsent(t *testing.T) {
	t.Parallel()
	root, _, proj := setupMonthlyBundle(t, "", `[{"at":"2026-05-01T12:00:00Z","projected_usd":1,"execution_id":"mtd-1"}]`)
	writeOneMTD(t, filepath.Join(root, ".verdict", "state", "41"),
		`[{"at":"2026-05-01T12:00:00Z","projected_usd":9`)
	st := monthlyState(t, root, &scripted{}, false)
	st.req.ConsentOverBudget = true
	ref := st.authorizeMonthlyCap(proj, spend.Policy{MonthlyCap: "10"})
	if ref == nil || ref.Code != "spend-unreadable" {
		t.Fatalf("monthly over an unreadable receipt = %v, want spend-unreadable", ref)
	}
	if !strings.Contains(ref.Message, "state/41/budget.json is not a JSON spend record") {
		t.Fatalf("refusal %q does not name the receipt", ref.Message)
	}
}

// TestSpendRefusesToAppendToABrokenLedger proves run's own receipt writer
// refuses the same way and leaves the ledger as it found it.
func TestSpendRefusesToAppendToABrokenLedger(t *testing.T) {
	t.Parallel()
	state, dir := spendState(t)
	state.req.ConsentOverBudget = true
	path := filepath.Join(dir, "budget.json")
	if err := os.WriteFile(path, []byte(`{"projected_usd":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ref := state.authorizeSpend(t.Context(), dir, 2)
	if ref == nil || ref.Code != "spend-unreadable" {
		t.Fatalf("append to a broken ledger = %v, want spend-unreadable", ref)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != `{"projected_usd":9}` {
		t.Fatalf("ledger = %q, %v, want it untouched", got, err)
	}
}

// TestSpendNeverWritesALedgerItCouldNotReadBack proves run's writer holds the
// rendered ledger to the reader's rules too.
func TestSpendNeverWritesALedgerItCouldNotReadBack(t *testing.T) {
	t.Parallel()
	state, dir := spendState(t)
	ref := state.updateLedger(t.Context(), dir, func(rows []any) []any {
		return append(rows, jq.NewObj("projected_usd", jq.Number("NaN")))
	})
	if ref == nil || ref.Code != codeRecordFailed || !strings.Contains(ref.Message, "would not read back") {
		t.Fatalf("append = %v, want record-failed", ref)
	}
	if _, err := os.Stat(filepath.Join(dir, "budget.json")); !os.IsNotExist(err) {
		t.Fatalf("budget.json stat = %v, want nothing written", err)
	}
}

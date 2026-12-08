package readcommon_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestSpendUnreadableNamesThreeAndCountsTheRest(t *testing.T) {
	t.Parallel()
	ref := readcommon.SpendUnreadable(errors.New("a"), errors.New("b"), errors.New("c"),
		errors.New("d"), errors.New("e"))
	want := "cannot count recorded spend, and an unreadable receipt is never $0: a; b; c (and 2 more)"
	if ref.Code != "spend-unreadable" || ref.Message != want {
		t.Fatalf("refusal = %s %q, want spend-unreadable %q", ref.Code, ref.Message, want)
	}
}

// TestCostRollupWarnsOnALedgerLinkedToNothing proves the report says so when
// the receipts it would list cannot be read.
func TestCostRollupWarnsOnALedgerLinkedToNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Symlink("gone", filepath.Join(dir, "budget.json")); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	res := readcommon.CostRollup(dir)
	if !slices.ContainsFunc(res.Warns, func(w string) bool { return strings.Contains(w, "budget.json unreadable") }) {
		t.Fatalf("warns = %q, want the unreadable ledger", res.Warns)
	}
}

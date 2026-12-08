package spend_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/spend"
)

var receiptNow = time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)

// bundleWith makes root's bundle 42 holding body at name.
func bundleWith(t *testing.T, root, name, body string) string {
	t.Helper()
	dir := filepath.Join(stateDirOf(root), "42")
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// wantUncounted fails unless the month scan names exactly the one receipt it
// could not count, with what is wrong and what to do.
func wantUncounted(t *testing.T, root string, parts ...string) {
	t.Helper()
	got := spend.AggregateMTD(stateDirOf(root), receiptNow)
	if len(got.Unreadable) != 1 {
		t.Fatalf("MTD = %+v, want one unreadable receipt, never a silent $0", got)
	}
	for _, part := range parts {
		if !strings.Contains(got.Unreadable[0].Error(), part) {
			t.Errorf("unreadable = %q, want it to say %q", got.Unreadable[0], part)
		}
	}
}

func TestNoLedgerIsNoSpend(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := bundleWith(t, root, "source.json", "{}")
	rows, err := spend.ReadLedger(dir)
	if rows != nil || err != nil {
		t.Fatalf("ReadLedger without a ledger = %v, %v, want nil, nil", rows, err)
	}
	if got := spend.AggregateMTD(stateDirOf(root), receiptNow); len(got.Unreadable) != 0 || got.KnownUSD != "" {
		t.Fatalf("MTD = %+v, want an empty, complete scan", got)
	}
}

func TestEmptyLedgerIsALedger(t *testing.T) {
	t.Parallel()
	rows, err := spend.ReadLedger(bundleWith(t, t.TempDir(), "budget.json", "[]"))
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("ReadLedger([]) = %#v, %v, want an empty ledger", rows, err)
	}
}

func TestABrokenLedgerIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"corrupt":          `{"at":`,
		"truncated":        `[{"at":"2026-05-02T12:00:00Z","projected_usd":9}`,
		"truncated to nil": ``,
		"two documents":    `[][]`,
		"not an array":     `{"at":"2026-05-02T12:00:00Z","projected_usd":9}`,
		"not rows":         `[9]`,
		"null":             `null`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			dir := bundleWith(t, root, "budget.json", body)
			if rows, err := spend.ReadLedger(dir); err == nil {
				t.Fatalf("ReadLedger(%q) = %v, want an error", body, rows)
			}
			wantUncounted(t, root, "42/budget.json is not a JSON spend record", "repair its JSON")
		})
	}
}

func TestAnOversizedLedgerIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bundleWith(t, root, "budget.json", "["+strings.Repeat(" ", 8<<20)+"]")
	wantUncounted(t, root, "42/budget.json is larger than any spend record")
}

func TestABrokenCostRecordIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cost.json", "chunks/chunk-01.cost.json"} {
		for kind, body := range map[string]string{
			"truncated": `{"at":"2026-05-02T12:00:00Z","est_usd":9`,
			"not rows":  `"9"`,
		} {
			t.Run(name+" "+kind, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				bundleWith(t, root, name, body)
				wantUncounted(t, root, "42/"+name+" is not a JSON spend record")
			})
		}
	}
}

func TestACostRecordMayBeOneObject(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bundleWith(t, root, "cost.json", `{"at":"2026-05-02T12:00:00Z","est_usd":9}`)
	if got := spend.AggregateMTD(stateDirOf(root), receiptNow); len(got.Unreadable) != 0 || got.KnownUSD != "9" {
		t.Fatalf("MTD = %+v, want 9 counted", got)
	}
}

func TestADirectoryWhereAReceiptBelongsIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"budget.json", "cost.json", "chunks/chunk-01.cost.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			bundleWith(t, root, name+"/inside", "")
			wantUncounted(t, root, "42/"+name+" is not a regular file", "move it aside")
		})
	}
}

func TestAFileWhereTheChunksBelongIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	bundleWith(t, root, "chunks", "")
	wantUncounted(t, root, "42/chunks is not a directory")
}

func TestAnIsolatedCheckoutHoldsNoReceipts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// The reviewed project's own file, not a verdict ledger.
	checkoutNamed(t, root, map[string]string{".git": "gitdir: elsewhere\n", "budget.json": `{"limit":1}`})
	if got := spend.AggregateMTD(stateDirOf(root), receiptNow); len(got.Unreadable) != 0 {
		t.Fatalf("MTD = %+v, want the checkout skipped", got)
	}
}

// TestABundleNamedLikeACheckoutIsStillCounted proves a name alone hides no
// receipt: only a linked worktree is skipped.
func TestABundleNamedLikeACheckoutIsStillCounted(t *testing.T) {
	t.Parallel()
	for name, files := range map[string]map[string]string{
		"no git entry":     {},
		"a git directory":  {".git/HEAD": "ref: refs/heads/main\n"},
		"another git file": {".git": "not a pointer\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			files["budget.json"] = `[{"at":"2026-05-02T12:00:00Z","projected_usd":3}]`
			checkoutNamed(t, root, files)
			if got := spend.AggregateMTD(stateDirOf(root), receiptNow); got.KnownUSD != "3" {
				t.Fatalf("MTD = %+v, want the receipt counted", got)
			}
		})
	}
}

// checkoutNamed writes files into a state entry named like a checkout.
func checkoutNamed(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(stateDirOf(root), ".worktree-mine", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestASpawnReceiptedBundleStillReportsABrokenCostRecord proves a bundle
// counted from its spawn receipts is still held to every file it carries.
func TestASpawnReceiptedBundleStillReportsABrokenCostRecord(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cost.json", "chunks/chunk-01.cost.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			bundleWith(t, root, "budget.json", `[{"at":"2026-05-15T12:00:00Z","scope":"spawn","projected_usd":0.2}]`)
			bundleWith(t, root, name, "{not json")
			wantUncounted(t, root, "42/"+name+" is not a JSON spend record")
		})
	}
}

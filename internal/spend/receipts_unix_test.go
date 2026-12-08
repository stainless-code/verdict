//go:build unix

package spend_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/spend"
)

const spentNine = `[{"at":"2026-05-02T12:00:00Z","projected_usd":9}]`

func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func TestALinkedReceiptIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"budget.json", "cost.json", "chunks/chunk-01.cost.json"} {
		// The first target is the real ledger beside the link.
		up := strings.Repeat("../", strings.Count(name, "/"))
		for kind, target := range map[string]string{"inside": up + "real.json", "dangling": "gone", "outside": "/dev/null"} {
			t.Run(name+" "+kind, func(t *testing.T) {
				t.Parallel()
				linkedReceipt(t, name, target)
			})
		}
	}
}

func linkedReceipt(t *testing.T, name, target string) {
	t.Helper()
	root := t.TempDir()
	dir := bundleWith(t, root, "real.json", spentNine)
	link(t, target, filepath.Join(dir, name))
	wantUncounted(t, root, "42/"+name+" is a symlink", "replace the link")
}

func TestAnUnreadableReceiptIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)
	// Each closed path, by the receipt written below it.
	for closed, file := range map[string]string{
		"budget.json": "budget.json",
		"cost.json":   "cost.json",
		"chunks":      "chunks/chunk-01.cost.json",
	} {
		t.Run(closed, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			closeOff(t, filepath.Join(bundleWith(t, root, file, spentNine), closed))
			wantUncounted(t, root, "42/"+closed+" cannot be read (permission denied)", "make it readable")
		})
	}
}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a path whatever its mode")
	}
}

// closeOff takes every permission from path until the test ends.
func closeOff(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(path, 0o700); err != nil {
			t.Error(err)
		}
	})
}

func TestAnUnreadableBundleIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	skipAsRoot(t)
	root := t.TempDir()
	closeOff(t, bundleWith(t, root, "budget.json", spentNine))
	got := spend.AggregateMTD(stateDirOf(root), receiptNow)
	if len(got.Unreadable) == 0 {
		t.Fatalf("MTD = %+v, want the closed bundle named", got)
	}
}

func TestALinkedBundleIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	for kind, target := range map[string]string{"to a directory": "..", "dangling": "gone"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			link(t, target, filepath.Join(stateDirOf(root), "42"))
			wantUncounted(t, root, "state/42 is a symlink")
		})
	}
}

func TestALinkToAFileIsNoBundle(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := bundleWith(t, root, "budget.json", spentNine)
	link(t, filepath.Join(dir, "budget.json"), filepath.Join(stateDirOf(root), "latest"))
	if got := spend.AggregateMTD(stateDirOf(root), receiptNow); len(got.Unreadable) != 0 || got.KnownUSD != "9" {
		t.Fatalf("MTD = %+v, want 9 and nothing unreadable", got)
	}
}

func TestALinkToNothingIsNoEmptyStateDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	link(t, "gone", stateDirOf(root))
	got := spend.AggregateMTD(stateDirOf(root), receiptNow)
	if len(got.Unreadable) != 1 {
		t.Fatalf("MTD = %+v, want the state directory named", got)
	}
}

// TestALinkedStoreDirectoryIsNeverNoSpend links each level of the store out of
// the repository, to what was there and to nothing, and every reader that
// enforces a ceiling must refuse rather than total zero.
func TestALinkedStoreDirectoryIsNeverNoSpend(t *testing.T) {
	t.Parallel()
	for _, level := range []string{".verdict", ".verdict/state", ".verdict/state/42"} {
		for kind, live := range map[string]bool{"live": true, "dangling": false} {
			t.Run(level+" "+kind, func(t *testing.T) {
				t.Parallel()
				root := t.TempDir()
				dir := bundleWith(t, root, "budget.json", spentNine)
				linkAway(t, filepath.Join(root, filepath.FromSlash(level)), live)
				wantUncounted(t, root, "is a symlink", "replace the link")
				wantNoTotal(t, dir)
			})
		}
	}
}

// linkAway replaces path with a link out of the tree: to what it held when
// live, otherwise to nothing.
func linkAway(t *testing.T, path string, live bool) {
	t.Helper()
	away := filepath.Join(t.TempDir(), "away")
	drop := os.RemoveAll
	if live {
		drop = func(from string) error { return os.Rename(from, away) }
	}
	if err := drop(path); err != nil {
		t.Fatal(err)
	}
	link(t, away, path)
}

// wantNoTotal fails unless the bundle's own readers refuse it.
func wantNoTotal(t *testing.T, dir string) {
	t.Helper()
	if rows, err := spend.ReadLedger(dir); err == nil || rows != nil {
		t.Errorf("ReadLedger = %v, %v, want a refusal", rows, err)
	}
	got := spend.BundleTotal(dir)
	if len(got.Unreadable) != 1 || got.KnownUSD != "" {
		t.Errorf("BundleTotal = %+v, want one unreadable and no total", got)
	}
}

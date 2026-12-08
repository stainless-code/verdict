//go:build unix

package fetchcore

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReceiptRefusesALinkedLedger(t *testing.T) {
	t.Parallel()
	for name, target := range map[string]string{"link": "real.json", "dangling link": "gone"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			refusesLinkedLedger(t, target)
		})
	}
}

// refusesLinkedLedger links budget.json to target beside a real ledger, and
// pins the refusal and the untouched link.
func refusesLinkedLedger(t *testing.T, target string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "real.json"), []byte(spentLedger), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "budget.json")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	ref, human := consentReceipt(dir)
	requireUncounted(t, ref, human, "is a symlink")
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Fatalf("a refused receipt replaced the link: %q, %v", got, err)
	}
}

func TestReceiptRefusesAnUnreadableLedger(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	dir := t.TempDir()
	writeLedgerFile(t, dir, spentLedger)
	path := filepath.Join(dir, "budget.json")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	ref, human := consentReceipt(dir)
	requireUncounted(t, ref, human, "cannot be read (permission denied)")
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ledgerBytes(t, dir); got != spentLedger {
		t.Fatalf("a refused receipt rewrote the ledger: %q", got)
	}
}

// TestAReceiptLockLinkedAwayRefusesAndCreatesNothing proves the receipt never
// creates a file through a planted lock, and gives the lock's remedy only.
func TestAReceiptLockLinkedAwayRefusesAndCreatesNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "never")
	if err := os.Symlink(target, filepath.Join(dir, "budget.json.lock")); err != nil {
		t.Fatal(err)
	}
	ref, _ := consentReceipt(dir)
	if ref == nil || ref.Code != "record-failed" {
		t.Fatalf("receipt = %v, want record-failed", ref)
	}
	if !strings.Contains(ref.Message, "remove it") || strings.Contains(ref.Message, "writable") {
		t.Fatalf("remedy = %q", ref.Message)
	}
	if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the link's target was created: %v", err)
	}
}

// TestAReceiptThatCannotBeWrittenRefuses proves a failed write refuses the run
// and leaves the recorded spend as it was.
func TestAReceiptThatCannotBeWrittenRefuses(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes into a directory whatever its mode")
	}
	dir := t.TempDir()
	writeLedgerFile(t, dir, spentLedger)
	// The lock file exists, so only the atomic write's new file is denied.
	if err := os.WriteFile(filepath.Join(dir, "budget.json.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { restore(t, dir) })
	ref, human := consentReceipt(dir)
	if ref == nil || ref.Code != "record-failed" || human != "" {
		t.Fatalf("receipt = %v (said %q), want record-failed", ref, human)
	}
	if got := ledgerBytes(t, dir); got != spentLedger {
		t.Fatalf("a failed write changed the ledger: %q", got)
	}
}

// restore reopens a directory a test closed, so its cleanup can remove it.
func restore(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Error(err)
	}
}

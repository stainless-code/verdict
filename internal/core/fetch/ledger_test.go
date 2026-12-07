package fetchcore

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/storelock"
)

const spentLedger = "[\n  {\n    \"at\": \"2026-01-01T00:00:00Z\",\n    \"projected_usd\": 9\n  }\n]\n"

// consentReceipt writes one armed receipt into dir.
func consentReceipt(dir string) (*core.RefusalError, string) {
	var human strings.Builder
	r := &session{Human: &human, Diag: io.Discard, warnings: new([]string)}
	st := budgetState{receiptNeeded: true, estTier: "standard"}
	ref := writeBudgetReceipt(r, &st, filepath.ToSlash(dir), "2026-01-02T03:04:05Z")
	return ref, human.String()
}

func ledgerBytes(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "budget.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestABusyLedgerIsNotCalledUnwritable(t *testing.T) {
	t.Parallel()
	busy := receiptFailed("budget.json", storelock.ErrBusy).Message
	if !strings.Contains(busy, "another run is writing it") || strings.Contains(busy, "writable") {
		t.Fatalf("busy remedy = %q", busy)
	}
}

func TestReceiptStartsALedgerOnlyWhenThereIsNone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if ref, _ := consentReceipt(dir); ref != nil {
		t.Fatal(ref)
	}
	first := ledgerBytes(t, dir)
	if !strings.HasPrefix(first, "[{\n  \"at\": \"2026-01-02T03:04:05Z\"") {
		t.Fatalf("fresh ledger = %q", first)
	}
}

func TestReceiptAppendsToTheSpendAlreadyRecorded(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeLedgerFile(t, dir, spentLedger)
	if ref, _ := consentReceipt(dir); ref != nil {
		t.Fatal(ref)
	}
	got := ledgerBytes(t, dir)
	want := strings.TrimSuffix(spentLedger, "\n]\n") + ",\n  {\n    \"at\": \"2026-01-02T03:04:05Z\","
	if !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "\n  }\n]\n") {
		t.Fatalf("appended ledger = %q, want it to start %q", got, want)
	}
}

func writeLedgerFile(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "budget.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// requireUncounted pins the refusal for a ledger nothing can count, and that
// nothing was announced as recorded.
func requireUncounted(t *testing.T, ref *core.RefusalError, human, why string) {
	t.Helper()
	if ref == nil || ref.Code != "spend-unreadable" {
		t.Fatalf("receipt = %v (said %q), want spend-unreadable", ref, human)
	}
	if !strings.Contains(ref.Message, "budget.json "+why) || human != "" {
		t.Fatalf("refusal %q (said %q), want it to name the ledger as one that %s", ref.Message, human, why)
	}
}

func TestReceiptRefusesABrokenLedger(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"corrupt":   "{not json",
		"truncated": spentLedger[:len(spentLedger)-4],
		"empty":     "",
		"object":    `{"at":"2026-01-01T00:00:00Z","projected_usd":9}`,
		"not rows":  `[9]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeLedgerFile(t, dir, body)
			ref, human := consentReceipt(dir)
			requireUncounted(t, ref, human, "is not a JSON spend record")
			if got := ledgerBytes(t, dir); got != body {
				t.Fatalf("a refused receipt rewrote the ledger: %q", got)
			}
		})
	}
}

// strictSettings chdirs into a fresh root whose settings require a known
// estimate, so a consented run with no history records a receipt, and seeds
// bundle name's ledger with body.
func strictSettings(t *testing.T, name, body string) (settings, dir string) {
	t.Helper()
	root := t.TempDir()
	t.Chdir(root)
	settings = filepath.Join(root, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"spend":{"require_known_estimate":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(".verdict", "state", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLedgerFile(t, dir, body)
	return settings, dir
}

// seededPRBundle puts body in PR 7's ledger and returns a consented fetch of
// it that needs a receipt.
func seededPRBundle(t *testing.T, body string) (*Request, string) {
	t.Helper()
	settings, dir := strictSettings(t, "7", body)
	var human, diag bytes.Buffer
	var warnings []string
	req := fetchTestReq(fetchHappyCommander(t), &human, &diag, &warnings)
	req.SettingsPath = settings
	req.Flags.BudgetConsent = true
	return req, dir
}

// TestConsentedFetchRefusesABrokenLedgerBeforeTheBundle proves the refusal
// comes at the spend gate: the run records nothing and builds no bundle.
func TestConsentedFetchRefusesABrokenLedgerBeforeTheBundle(t *testing.T) {
	req, dir := seededPRBundle(t, "{not json")
	_, err := Run(context.Background(), req)
	requireNamedLedger(t, requireRefusal(t, err, "spend-unreadable"))
	if got := ledgerBytes(t, dir); got != "{not json" {
		t.Fatalf("ledger = %q, want it untouched", got)
	}
	requireNoBundle(t, dir)
}

func requireNamedLedger(t *testing.T, ref *core.RefusalError) {
	t.Helper()
	if !strings.Contains(ref.Message, "budget.json is not a JSON spend record") {
		t.Fatalf("refusal %q does not name the ledger", ref.Message)
	}
}

// requireNoBundle fails when the run built past the spend gate.
func requireNoBundle(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "procedure.md")); !os.IsNotExist(err) {
		t.Fatalf("procedure.md stat = %v, want no bundle built past the gate", err)
	}
}

func TestConsentedFetchAppendsToAReadableLedger(t *testing.T) {
	req, dir := seededPRBundle(t, spentLedger)
	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := ledgerBytes(t, dir); !strings.Contains(got, `"projected_usd": 9`) || !strings.Contains(got, "--consent-over-budget") {
		t.Fatalf("ledger = %q, want the old row and the new receipt", got)
	}
}

// TestConsentedLocalFetchRefusesABrokenLedger is the fetch-local gate.
func TestConsentedLocalFetchRefusesABrokenLedger(t *testing.T) {
	settings, dir := strictSettings(t, "local-mine", "{not json")
	var human, diag bytes.Buffer
	var streamed []string
	req := localScriptReq(stagedLocalCommander(t, cleanStagedDiff), &human, &diag, &streamed, nil,
		LocalFlags{Staged: true, BudgetConsent: true})
	req.SettingsPath = settings
	_, err := RunLocal(context.Background(), req)
	requireNamedLedger(t, requireRefusal(t, err, "spend-unreadable"))
	requireNoBundle(t, dir)
}

// TestCostEstimateNamesAnUnreadableLedger proves history the estimate cannot
// read is said, not silently dropped.
func TestCostEstimateNamesAnUnreadableLedger(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeLedger(t, root, "42", "{not json")
	var warnings []string
	r := &session{repoRoot: root, Human: io.Discard, Diag: io.Discard, warnings: &warnings}
	var st budgetState
	if err := costEstimate(r, &st, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(warnings, "\n"); !strings.Contains(got, "cost history unreadable") ||
		!strings.Contains(got, "state/42/budget.json") {
		t.Fatalf("warnings = %q, want the ledger named", got)
	}
}

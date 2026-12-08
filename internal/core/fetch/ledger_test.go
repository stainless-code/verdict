package fetchcore

import (
	"bytes"
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/storelock"
)

const spentLedger = "[\n  {\n    \"at\": \"2026-01-01T00:00:00Z\",\n    \"projected_usd\": 9\n  }\n]\n"

// consentReceipt writes one armed receipt into dir.
func consentReceipt(dir string) (*core.RefusalError, string) {
	return writeArmed(context.Background(), dir, &budgetState{receiptNeeded: true, estTier: "standard"})
}

func writeArmed(ctx context.Context, dir string, st *budgetState) (*core.RefusalError, string) {
	var human strings.Builder
	r := &session{Human: &human, Diag: io.Discard, warnings: new([]string)}
	ref := writeBudgetReceipt(ctx, r, st, filepath.ToSlash(dir), "2026-01-02T03:04:05Z")
	return ref, human.String()
}

// paddedLedger is a readable one-row ledger short bytes under the read limit.
func paddedLedger(short int) string {
	const open, closing = `[{"a":"`, `"}]`
	return open + strings.Repeat("x", int(jq.MaxCostBytes)-len(open)-len(closing)-short) + closing
}

// requireUnrecorded pins record-failed naming why, with the ledger left as it
// was.
func requireUnrecorded(t *testing.T, ref *core.RefusalError, dir, why, before string) {
	t.Helper()
	if ref == nil || ref.Code != "record-failed" || !strings.Contains(ref.Message, why) {
		t.Fatalf("receipt = %.300v, want record-failed saying %q", ref, why)
	}
	if got := ledgerBytes(t, dir); got != before {
		t.Fatalf("a refused receipt rewrote the ledger (%d bytes, was %d)", len(got), len(before))
	}
}

// TestReceiptNeverWritesALedgerTheNextReadRefuses proves the rendered ledger is
// held to the reader's rules before it replaces the file.
func TestReceiptNeverWritesALedgerTheNextReadRefuses(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body, estimate, why string
	}{
		"oversize":    {paddedLedger(40), "", "larger than any spend record"},
		"invalid row": {spentLedger, "NaN", "would not read back"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeLedgerFile(t, dir, tc.body)
			ref, _ := writeArmed(t.Context(), dir,
				&budgetState{receiptNeeded: true, estTier: "standard", estUSD: tc.estimate})
			requireUnrecorded(t, ref, dir, tc.why, tc.body)
		})
	}
}

// TestACanceledFetchRecordsNoReceipt proves the wait for the ledger's lock
// ends with the run: another writer holds the lock, and the cancel arrives
// while the fetch is waiting for it.
func TestACanceledFetchRecordsNoReceipt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeLedgerFile(t, dir, spentLedger)
	release, err := storelock.Acquire(filepath.Join(dir, spend.LedgerFile), storelock.DefaultWait)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	synctest.Test(t, func(t *testing.T) {
		t.Helper()
		cancelWhileWaiting(t, dir)
	})
	if got := ledgerBytes(t, dir); got != spentLedger {
		t.Fatalf("a canceled run rewrote the ledger: %q", got)
	}
}

// cancelWhileWaiting starts the receipt against a held lock, cancels it once it
// is waiting, and pins the canceled refusal. It runs inside a synctest bubble.
func cancelWhileWaiting(t *testing.T, dir string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var ref *core.RefusalError
	var human string
	done := make(chan struct{})
	go func() {
		defer close(done)
		ref, human = writeArmed(ctx, dir, &budgetState{receiptNeeded: true, estTier: "standard"})
	}()
	synctest.Wait() // parked between two looks at the held lock
	select {
	case <-done:
		t.Fatalf("receipt = %v before the cancel, want it waiting for the lock", ref)
	default:
	}
	start := time.Now() // the bubble's clock: it moves only while all are blocked
	cancel()
	<-done
	if waited := time.Since(start); waited >= storelock.DefaultWait {
		t.Errorf("the receipt gave up after %v, want the cancel to end the wait", waited)
	}
	if ref == nil || ref.Code != codeCanceled || human != "" {
		t.Fatalf("receipt = %v (said %q), want canceled", ref, human)
	}
}

// staleBundle seeds the files an earlier fetch left beside the ledger.
func staleBundle(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"PR.json", "full.diff", "controls.json", "incremental.diff", "incremental.diff.note"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// bundleFiles reads every file in dir by name.
func bundleFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = string(raw)
	}
	return files
}

func requireSameBundle(t *testing.T, dir string, before map[string]string) {
	t.Helper()
	after := bundleFiles(t, dir)
	names := func(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }
	if !maps.Equal(before, after) {
		t.Fatalf("a refused fetch changed the bundle: had %q, has %q", names(before), names(after))
	}
}

// requireRefusedUntouched pins a refusal that names the ledger and changes no
// file in the bundle.
func requireRefusedUntouched(t *testing.T, err error, code, dir string, before map[string]string) {
	t.Helper()
	if ref := requireRefusal(t, err, code); !strings.Contains(ref.Message, "budget.json") {
		t.Fatalf("refusal %.300q does not name the ledger", ref.Message)
	}
	requireSameBundle(t, dir, before)
}

// refusedLedgers are the ledgers a consented fetch cannot append to.
func refusedLedgers() map[string]struct{ body, code string } {
	return map[string]struct{ body, code string }{
		"unreadable": {"{not json", "spend-unreadable"},
		"full":       {paddedLedger(1024), "record-failed"},
	}
}

// TestARefusedConsentedFetchLeavesTheBundleUntouched proves the ledger is
// checked before the fetch writes or removes anything in an existing bundle.
func TestARefusedConsentedFetchLeavesTheBundleUntouched(t *testing.T) {
	for name, tc := range refusedLedgers() {
		t.Run(name, func(t *testing.T) {
			req, dir := seededPRBundle(t, tc.body)
			staleBundle(t, dir)
			before := bundleFiles(t, dir)
			_, err := Run(context.Background(), req)
			requireRefusedUntouched(t, err, tc.code, dir, before)
		})
	}
}

// TestARefusedConsentedLocalFetchLeavesTheBundleUntouched is the fetch-local
// order.
func TestARefusedConsentedLocalFetchLeavesTheBundleUntouched(t *testing.T) {
	for name, tc := range refusedLedgers() {
		t.Run(name, func(t *testing.T) {
			req, dir := seededLocalBundle(t, tc.body)
			staleBundle(t, dir)
			before := bundleFiles(t, dir)
			_, err := RunLocal(context.Background(), req)
			requireRefusedUntouched(t, err, tc.code, dir, before)
		})
	}
}

// TestCostEstimateReadsABundleNamedLikeACheckout proves history is skipped only
// for what is a checkout, not for a name.
func TestCostEstimateReadsABundleNamedLikeACheckout(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeLedger(t, root, ".worktree-mine", "{not json")
	writeLedger(t, root, ".worktree-real", `{"limit":1}`)
	gitFile := filepath.Join(root, ".verdict", "state", ".worktree-real", ".git")
	if err := os.WriteFile(gitFile, []byte("gitdir: elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, bad := measuredRunRecs(root)
	if len(bad) != 1 || !strings.HasSuffix(bad[0], "state/.worktree-mine/budget.json") {
		t.Fatalf("unreadable = %q, want only the bundle that is no checkout", bad)
	}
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

// TestConsentedFetchRefusesABrokenLedgerBeforeTheBundle proves a consented run
// records nothing and builds no bundle over a ledger it cannot read.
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

// seededLocalBundle is [seededPRBundle] for fetch-local.
func seededLocalBundle(t *testing.T, body string) (*LocalRequest, string) {
	t.Helper()
	settings, dir := strictSettings(t, "local-mine", body)
	var human, diag bytes.Buffer
	var streamed []string
	req := localScriptReq(stagedLocalCommander(t, cleanStagedDiff), &human, &diag, &streamed, nil,
		LocalFlags{Staged: true, BudgetConsent: true})
	req.SettingsPath = settings
	return req, dir
}

// TestConsentedLocalFetchRefusesABrokenLedger is the fetch-local gate.
func TestConsentedLocalFetchRefusesABrokenLedger(t *testing.T) {
	req, dir := seededLocalBundle(t, "{not json")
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

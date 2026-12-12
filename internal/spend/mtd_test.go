package spend_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/spend"
)

func stateDirOf(root string) string {
	return filepath.Join(root, ".verdict", "state")
}

func writeReceipt(t *testing.T, root, body string) {
	t.Helper()
	dir := filepath.Join(root, ".verdict", "state", "42")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "budget.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMTDAggregatesCurrentMonth(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-01T12:00:00Z","projected_usd":1.5},{"at":"2026-05-10T12:00:00Z","projected_usd":0.5}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.Month != "2026-05" {
		t.Fatalf("month = %q, want 2026-05", got.Month)
	}
	if got.KnownUSD != "2" {
		t.Fatalf("KnownUSD = %q, want 2", got.KnownUSD)
	}
	if got.KnownCount != 2 || got.UnknownCount != 0 {
		t.Fatalf("counts = %d/%d, want 2/0", got.KnownCount, got.UnknownCount)
	}
}

func TestMTDExcludesPriorMonth(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-01T12:00:00Z","projected_usd":1},{"at":"2026-04-28T12:00:00Z","projected_usd":99}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "1" {
		t.Fatalf("KnownUSD = %q, want 1 (prior month excluded)", got.KnownUSD)
	}
}

func TestMTDUnknownStaysUnknown(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":null},{"at":"2026-05-03T12:00:00Z","projected_usd":0.5}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "0.5" {
		t.Fatalf("KnownUSD = %q, want 0.5", got.KnownUSD)
	}
	if got.UnknownCount != 1 {
		t.Fatalf("UnknownCount = %d, want 1", got.UnknownCount)
	}
}

func TestMTDExactDecimal(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-01T00:00:00Z","projected_usd":0.1},{"at":"2026-05-02T00:00:00Z","projected_usd":0.2}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "0.3" {
		t.Fatalf("KnownUSD = %q, want exact 0.3", got.KnownUSD)
	}
}

func TestMTDNoReceipts(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "" || got.KnownCount != 0 || got.UnknownCount != 0 {
		t.Fatalf("empty = %+v, want zero", got)
	}
}

func TestMTDCostJSON(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(root, ".verdict", "state", "42")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `[{"at":"2026-05-02T12:00:00Z","est_usd":2.5},{"at":"2026-05-03T12:00:00Z","est_usd":null}]`
	if err := os.WriteFile(filepath.Join(dir, "cost.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "2.5" || got.UnknownCount != 1 {
		t.Fatalf("cost MTD = %+v, want 2.5/1 unknown", got)
	}
}

func TestMTDSingleSourcePerBundle(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(root, ".verdict", "state", "42")
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("budget.json", `[{"at":"2026-05-02T12:00:00Z","projected_usd":5,"execution_id":"exec-1"}]`)
	writeFile("cost.json", `[{"at":"2026-05-02T12:00:00Z","est_usd":5}]`)
	writeFile(filepath.Join("chunks", "a.cost.json"), `[{"at":"2026-05-02T12:00:00Z","est_usd":5}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "5" || got.KnownCount != 1 {
		t.Fatalf("single-source MTD = %+v, want known 5 count 1 (not 15)", got)
	}
}

func TestMTDCostAndChunkMergeAsOneSource(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(root, ".verdict", "state", "42")
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("budget.json", `[{"at":"2026-05-02T12:00:00Z","projected_usd":50}]`)
	writeFile("cost.json", `[{"at":"2026-05-02T12:00:00Z","est_usd":1}]`)
	writeFile(filepath.Join("chunks", "chunk-a.cost.json"), `[{"at":"2026-05-02T12:00:00Z","est_usd":2}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "3" || got.KnownCount != 2 {
		t.Fatalf("recorded MTD = %+v, want known 3 count 2 (ledger excluded)", got)
	}
}

func TestMTDBudgetDedupeByExecutionID(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":5,"execution_id":"exec-1"},{"at":"2026-05-02T12:00:01Z","projected_usd":5,"execution_id":"exec-1"}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "5" || got.KnownCount != 1 {
		t.Fatalf("deduped MTD = %+v, want known 5 count 1", got)
	}
}

func TestMTDBudgetDedupeByProjectionSHA(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":5,"projection_sha256":"sha-a"},{"at":"2026-05-02T12:00:01Z","projected_usd":5,"projection_sha256":"sha-a"},{"at":"2026-05-02T12:00:02Z","projected_usd":2,"projection_sha256":"sha-b"}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "7" || got.KnownCount != 2 {
		t.Fatalf("deduped MTD = %+v, want known 7 count 2", got)
	}
}

func TestMTDOffsetTimestampsBucketByUTC(t *testing.T) {
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	writeReceipt(t, root, `[{"at":"2026-06-01T02:00:00+05:00","projected_usd":7}]`)
	if got := spend.AggregateMTD(stateDirOf(root), now); got.KnownUSD != "7" {
		t.Fatalf("offset-in-May MTD = %+v, want known 7", got)
	}
	root = t.TempDir()
	writeReceipt(t, root, `[{"at":"2026-05-31T23:30:00-05:00","projected_usd":7}]`)
	if got := spend.AggregateMTD(stateDirOf(root), now); got.KnownUSD != "" || got.KnownCount != 0 {
		t.Fatalf("offset-in-June MTD = %+v, want empty", got)
	}
}

func TestMTDRejectsStringEncodedNumbers(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":"7"}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "" || got.UnknownCount != 1 {
		t.Fatalf("string-number MTD = %+v, want unknown 1 (strict JSON number)", got)
	}
}

func TestMTDRejectsNegativeNumbers(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":-5}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "" || got.UnknownCount != 1 {
		t.Fatalf("negative MTD = %+v, want unknown 1 (negative is unknown)", got)
	}
}

func TestMTDBoundsHugeExponents(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":1e100000},{"at":"2026-05-03T12:00:00Z","projected_usd":1}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "1" || got.UnknownCount != 1 {
		t.Fatalf("huge-exponent MTD = %+v, want known 1 with the 1e100000 number unknown", got)
	}
}

func TestMTDUnreadableStateDirWarns(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	if err := os.WriteFile(state, []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := spend.AggregateMTD(state, time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC))
	if len(got.Unreadable) != 1 {
		t.Fatalf("unreadable state dir = %+v, want it named (not silent zero)", got)
	}
}

func TestMTDMissingStateDirIsSilent(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	got := spend.AggregateMTD(state, time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC))
	if len(got.Unreadable) != 0 || got.KnownUSD != "" || got.KnownCount != 0 || got.UnknownCount != 0 {
		t.Fatalf("missing state dir = %+v, want silent empty result (no warning)", got)
	}
}

func TestMTDMonthBoundaryUTC(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	root := t.TempDir()
	writeReceipt(t, root, `[{"at":"2026-05-31T23:59:59Z","projected_usd":10},{"at":"2026-06-01T00:00:00Z","projected_usd":1}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.Month != "2026-06" || got.KnownUSD != "1" {
		t.Fatalf("boundary = %+v, want month 2026-06 known 1", got)
	}
}

func TestMonthlyExceedsExact(t *testing.T) {
	if !spend.Exceeds("0.300000000000000001", "0.3") {
		t.Fatal("exact decimal above 0.3 not detected")
	}
	if spend.Exceeds("0.3", "0.3") {
		t.Fatal("equal is not exceeds")
	}
	if spend.Exceeds("0.3", "0.300000000000000001") {
		t.Fatal("smaller exceeds larger")
	}
}

func parseAmountText(lit string) (string, bool) {
	got, ok := spend.ParseAmount(lit)
	if got == nil {
		return "", ok
	}
	return got.RatString(), ok
}

func TestParseAmountBoundsExact(t *testing.T) {
	// 1 followed by 63 zeros is 64 characters; one more zero crosses the cap.
	lit64 := "1" + "0000000000" + "0000000000" + "0000000000" + "0000000000" + "0000000000" + "0000000000" + "000"
	lit65 := "1" + "0000000000" + "0000000000" + "0000000000" + "0000000000" + "0000000000" + "0000000000" + "0000"
	if len(lit64) != 64 || len(lit65) != 65 {
		t.Fatalf("fixture lengths = %d/%d, want 64/65", len(lit64), len(lit65))
	}
	cases := []struct {
		lit  string
		want string
		ok   bool
	}{
		{lit: "0", want: "0", ok: true},
		{lit: "-1", ok: false},
		{lit: "1e3", want: "1000", ok: true},
		{lit: "1.5e2", want: "150", ok: true},
		{lit: "1e-3", want: "1/1000", ok: true},
		{lit: "1e-12", want: "1/1000000000000", ok: true},
		{lit: "1e-13", ok: false},
		{lit: "1e12", want: "1000000000000", ok: true},
		{lit: "1e13", ok: false},
		{lit: "1e99999999999999999999", ok: false},
		{lit: lit64, want: lit64, ok: true},
		{lit: lit65, ok: false},
	}
	for _, tc := range cases {
		gotText, ok := parseAmountText(tc.lit)
		if ok != tc.ok || gotText != tc.want {
			t.Errorf("ParseAmount(%q) = %s, %t; want %s, %t", tc.lit, gotText, ok, tc.want, tc.ok)
		}
	}
}

func TestMTDZeroCostRecordIsKnownZero(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeCost(t, root, "42", `[{"at":"2026-05-02T12:00:00Z","est_usd":0}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "0" || got.KnownCount != 1 || got.UnknownCount != 0 {
		t.Fatalf("zero cost MTD = %+v, want known 0 count 1 unknown 0", got)
	}
}

func TestMTDRecordedCostBeforeMeasuredOwnerCounts(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 13, 0, 0, 0, time.UTC)
	writeLedger(t, root, "42", `[{"at":"2026-05-15T12:00:00Z","execution_id":"exec-e","scope":"invocation",`+
		`"invocation_id":"exec-e@1","projected_usd":2,"priced_by":"measured"}]`)
	writeCost(t, root, "42", `[{"at":"2026-05-15T11:00:00Z","execution_id":"exec-e","est_usd":7},`+
		`{"at":"2026-05-15T12:00:00Z","execution_id":"exec-e","est_usd":9}]`)
	// The 11:00 record predates its measured owner, so it counts; the 12:00
	// record is owned by that owner, so only the measured 2 joins the 7.
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "9" || got.KnownCount != 2 || got.UnknownCount != 0 {
		t.Fatalf("ownership-gate MTD = %+v, want known 9 count 2 (7 before + measured 2)", got)
	}
}

func TestMTDManifestChunkOutsideGlobCounts(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(root, ".verdict", "state", "42")
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("cost.json", `[{"at":"2026-05-02T12:00:00Z","est_usd":1}]`)
	writeFile(filepath.Join("chunks", "alpha.cost.json"), `[{"at":"2026-05-02T12:00:00Z","est_usd":2}]`)
	writeFile(filepath.Join("chunks", "manifest.json"), `{"chunks":[{"name":"alpha"}]}`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "3" || got.KnownCount != 2 || got.UnknownCount != 0 {
		t.Fatalf("manifest-chunk MTD = %+v, want known 3 count 2 (cost.json 1 + manifest chunk 2)", got)
	}
}

func TestReadBundleFilePresentAndMissing(t *testing.T) {
	root := t.TempDir()
	writeBundleFiles(t, root, map[string]string{"hello.txt": "literal-bytes"})
	dir := filepath.Join(root, ".verdict", "state", "42")
	if got := spend.ReadBundleFile(dir, "hello.txt"); string(got) != "literal-bytes" {
		t.Fatalf("present bundle file = %q, want %q", got, "literal-bytes")
	}
	if got := spend.ReadBundleFile(dir, "missing.txt"); got != nil {
		t.Fatalf("missing bundle file = %q, want nil", got)
	}
}

func writeBundleFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	dir := filepath.Join(root, ".verdict", "state", "42")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMTDPriorMonthCostDoesNotSuppressCurrentLedger(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeBundleFiles(t, root, map[string]string{
		"cost.json":   `[{"at":"2026-04-15T12:00:00Z","est_usd":99}]`,
		"budget.json": `[{"at":"2026-05-02T12:00:00Z","projected_usd":5}]`,
	})
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "5" || got.KnownCount != 1 {
		t.Fatalf("prior-month suppression = %+v, want known 5 count 1 from current-month ledger", got)
	}
}

func TestMTDSameMonthExecLevelSuppression(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeBundleFiles(t, root, map[string]string{
		"cost.json":   `[{"at":"2026-05-02T12:00:00Z","est_usd":5,"execution_id":"exec-1"}]`,
		"budget.json": `[{"at":"2026-05-02T12:00:00Z","projected_usd":5,"execution_id":"exec-1"},{"at":"2026-05-03T12:00:00Z","projected_usd":3,"execution_id":"exec-2"}]`,
	})
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "8" || got.KnownCount != 2 {
		t.Fatalf("exec-level MTD = %+v, want known 8 count 2 (exec-1 once from cost, exec-2 once from ledger)", got)
	}
}

func TestMTDLegacyCostUsesTimestampGate(t *testing.T) {
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	writeBundleFiles(t, root, map[string]string{
		"cost.json":   `[{"at":"2026-05-02T12:00:00Z","est_usd":5}]`,
		"budget.json": `[{"at":"2026-05-02T11:55:00Z","projected_usd":5}]`,
	})
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "5" || got.KnownCount != 1 {
		t.Fatalf("legacy earlier-gate = %+v, want known 5 (no double count)", got)
	}
	root = t.TempDir()
	writeBundleFiles(t, root, map[string]string{
		"cost.json":   `[{"at":"2026-05-02T12:00:00Z","est_usd":5}]`,
		"budget.json": `[{"at":"2026-05-02T11:55:00Z","projected_usd":5},{"at":"2026-05-02T14:00:00Z","projected_usd":3}]`,
	})
	got = spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "8" || got.KnownCount != 2 {
		t.Fatalf("legacy later-gate = %+v, want known 8 (earlier suppressed, later counted)", got)
	}
}

func TestMTDIdentifiedCostDoesNotCoverUnidentifiedRow(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeBundleFiles(t, root, map[string]string{
		"cost.json": `[{"at":"2026-05-02T12:00:00Z","est_usd":5},` +
			`{"at":"2026-05-02T16:00:00Z","est_usd":2,"execution_id":"exec-3"}]`,
		"budget.json": `[{"at":"2026-05-02T12:00:00Z","projected_usd":5},` +
			`{"at":"2026-05-02T14:00:00Z","projected_usd":3}]`,
	})
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "10" || got.KnownCount != 3 {
		t.Fatalf("mixed MTD = %+v, want known 10 count 3 (5 recorded + 3 consented + 2 recorded)", got)
	}
}

func TestMTDResumedProjectionAfterRecordedCost(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeBundleFiles(t, root, map[string]string{
		"cost.json": `[{"at":"2026-05-02T12:00:00Z","est_usd":2,"execution_id":"exec-1"}]`,
		"budget.json": `[{"at":"2026-05-02T11:55:00Z","projected_usd":2,"execution_id":"exec-1"},` +
			`{"at":"2026-05-02T12:05:00Z","projected_usd":2,"execution_id":"exec-1"}]`,
	})
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "4" || got.KnownCount != 2 {
		t.Fatalf("resumed MTD = %+v, want known 4 count 2 (recorded 2 + resumed projection 2)", got)
	}
}

func TestMTDUnidentifiedCostCoversIdentifiedRow(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeBundleFiles(t, root, map[string]string{
		"cost.json":   `[{"at":"2026-05-02T12:00:00Z","est_usd":5}]`,
		"budget.json": `[{"at":"2026-05-02T11:55:00Z","projected_usd":5,"execution_id":"exec-1"}]`,
	})
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "5" || got.KnownCount != 1 {
		t.Fatalf("identified-row gate = %+v, want known 5 count 1 (one authorization)", got)
	}
}

func TestMTDRecordedCostAbsorbsEarlierProjections(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeBundleFiles(t, root, map[string]string{
		"cost.json": `[{"at":"2026-05-02T12:00:00Z","est_usd":2,"execution_id":"exec-1"},` +
			`{"at":"2026-05-02T14:00:00Z","est_usd":2,"execution_id":"exec-1"}]`,
		"budget.json": `[{"at":"2026-05-02T11:55:00Z","projected_usd":2,"execution_id":"exec-1"},` +
			`{"at":"2026-05-02T12:05:00Z","projected_usd":2,"execution_id":"exec-1"}]`,
	})
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "4" || got.KnownCount != 2 {
		t.Fatalf("measured MTD = %+v, want known 4 count 2 (two measured $2 records, no projection)", got)
	}
}

func TestMTDPartialProjectionCountsKnownSubtotal(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":null,`+
		`"projection":{"total_usd":null,"known_subtotal_usd":2,"unknown_phases":["finder-2-discovery-1"]}},`+
		`{"at":"2026-05-03T12:00:00Z","projected_usd":1}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "3" || got.KnownCount != 1 || got.UnknownCount != 1 {
		t.Fatalf("partial-projection MTD = %+v, want known 3, 1 priced, 1 unknown (2 + 1)", got)
	}
}

func TestMTDPartialProjectionAloneReportsSubtotal(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":null,`+
		`"projection":{"known_subtotal_usd":2,"unknown_phases":["finder-2-discovery-1"]}}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "2" || got.KnownCount != 0 || got.UnknownCount != 1 {
		t.Fatalf("partial-only MTD = %+v, want known 2, 0 priced, 1 unknown", got)
	}
}

func TestMTDNullProjectionWithoutSubtotalStaysUnknown(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeReceipt(t, root, `[{"at":"2026-05-02T12:00:00Z","projected_usd":null,`+
		`"projection":{"total_usd":null,"known_subtotal_usd":null,"unknown_phases":["finder-1-discovery-1"]}},`+
		`{"at":"2026-05-03T12:00:00Z","projected_usd":"7"}]`)
	got := spend.AggregateMTD(stateDirOf(root), now)
	if got.KnownUSD != "" || got.KnownCount != 0 || got.UnknownCount != 2 {
		t.Fatalf("unpriced MTD = %+v, want no known amount and 2 unknown rows", got)
	}
}

func TestBundleTotalReadsOneBundleAcrossMonths(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 6, 1, 0, 0, 5, 0, time.UTC)
	mine := writeCost(t, root, "local-loop-1",
		`[{"at":"2026-05-31T23:59:59Z","est_usd":0.25},{"at":"2026-06-01T00:00:02Z","est_usd":0.5},{"at":"2026-06-01T00:00:03Z"}]`)
	writeCost(t, root, "local-loop-2", `{"at":"2026-06-01T00:00:01Z","est_usd":9}`)
	got := spend.BundleTotal(mine)
	if got.KnownUSD != "0.75" || got.KnownCount != 2 || got.UnknownCount != 1 {
		t.Fatalf("BundleTotal = %+v, want 0.75 known across the boundary and one unknown", got)
	}
	if all := spend.AggregateMTD(stateDirOf(root), now); all.KnownUSD != "9.5" {
		t.Fatalf("AggregateMTD = %+v, want June only (9.5)", all)
	}
}

func TestSpawnReceiptedBundleIsCountedFromItsReceipts(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	dir := writeCost(t, root, "local-loop-1", `{"at":"2026-05-15T12:00:00Z","est_usd":0.5}`)
	ledger := `[{"at":"2026-05-15T12:00:00Z","execution_id":"loop-x-1-review-1","scope":"spawn",` +
		`"projected_usd":0.2,"priced_by":"measured"}]`
	if err := os.WriteFile(filepath.Join(dir, "budget.json"), []byte(ledger), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := spend.AggregateMTD(stateDirOf(root), now); got.KnownUSD != "0.2" || got.UnknownCount != 0 {
		t.Fatalf("AggregateMTD = %+v, want only the measured 0.2", got)
	}
	writeCost(t, root, "42", `{"at":"2026-05-15T12:00:00Z","est_usd":0.5}`)
	if got := spend.AggregateMTD(stateDirOf(root), now); got.KnownUSD != "0.7" {
		t.Fatalf("AggregateMTD = %+v, want a bundle without spawn receipts still counting its cost.json", got)
	}
}

func TestSettledInvocationsOfOneExecutionEachCount(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)
	writeLedger(t, root, "42", `[`+
		`{"at":"2026-05-15T10:00:00Z","execution_id":"e","invocation_id":"e@1","projected_usd":0.3,"priced_by":"measured"},`+
		`{"at":"2026-05-15T11:00:00Z","execution_id":"e","invocation_id":"e@2","projected_usd":0.2,"priced_by":"measured"},`+
		`{"at":"2026-05-15T11:30:00Z","execution_id":"f","invocation_id":"f@1","projected_usd":1},`+
		`{"at":"2026-05-15T11:40:00Z","execution_id":"f","invocation_id":"f@2","projected_usd":1}]`)
	if got := spend.AggregateMTD(stateDirOf(root), now); got.KnownUSD != "2.5" {
		t.Fatalf("AggregateMTD = %+v, want both settled invocations (0.5) and both authorizations (2)", got)
	}
}

func TestMeasuredInvocationOutranksTheSelfReport(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 5, 15, 13, 0, 0, 0, time.UTC)
	writeLedger(t, root, "42", `[{"at":"2026-05-15T12:00:00Z","execution_id":"e","scope":"invocation",`+
		`"invocation_id":"e@1","projected_usd":2,"priced_by":"measured"}]`)
	writeCost(t, root, "42", `{"at":"2026-05-15T12:00:05Z","est_usd":0.05}`)
	if got := spend.AggregateMTD(stateDirOf(root), now); got.KnownUSD != "2" {
		t.Fatalf("AggregateMTD = %+v, want the measured 2, never the self-reported 0.05", got)
	}
	writeLedger(t, root, "42", `[`+
		`{"at":"2026-05-15T10:00:00Z","execution_id":"e","scope":"invocation","invocation_id":"e@1","projected_usd":0.3,"priced_by":"tokens"},`+
		`{"at":"2026-05-15T11:00:00Z","execution_id":"e","scope":"invocation","invocation_id":"e@2","projected_usd":1}]`)
	writeCost(t, root, "42", `{"at":"2026-05-15T11:30:00Z","est_usd":0.8}`)
	if got := spend.AggregateMTD(stateDirOf(root), now); got.KnownUSD != "1.1" {
		t.Fatalf("AggregateMTD = %+v, want the measured 0.3 plus the newer invocation's 0.8 self-report", got)
	}
}

func writeCost(t *testing.T, root, bundle, body string) string {
	t.Helper()
	dir := filepath.Join(stateDirOf(root), bundle)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cost.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestMedianMeasuredProjectsFromMeasuredSpawnsOnly(t *testing.T) {
	root := t.TempDir()
	rows := func(rs ...string) string { return "[" + strings.Join(rs, ",") + "]" }
	row := func(agent, model, by string, usd string) string {
		return `{"at":"2026-05-01T00:00:00Z","execution_id":"x","scope":"spawn","agent":"` + agent +
			`","model":"` + model + `","projected_usd":` + usd + `,"priced_by":"` + by + `"}`
	}
	writeLedger(t, root, "local-a", rows(row("claude", "", "measured", "0.1"), row("claude", "", "tokens", "0.5"),
		row("claude", "", "agent", "9"), row("claude", "", "projected", "9"), row("codex", "", "measured", "9")))
	writeLedger(t, root, "local-b", rows(row("claude", "", "measured", "0.3"), row("claude", "opus", "measured", "9"),
		`{"at":"2026-05-01T00:00:00Z","execution_id":"y","scope":"invocation","projected_usd":9,"priced_by":"measured"}`))
	if got, ok := spend.MedianMeasured(stateDirOf(root), "claude", ""); !ok || got != "0.3" {
		t.Fatalf("odd median = %s %v, want 0.3", got, ok)
	}
	writeLedger(t, root, "local-c", rows(row("claude", "", "measured", "0.6")))
	if got, ok := spend.MedianMeasured(stateDirOf(root), "claude", ""); !ok || got != "0.4" {
		t.Fatalf("even median = %s %v, want 0.4", got, ok)
	}
	if _, ok := spend.MedianMeasured(stateDirOf(root), "opencode", ""); ok {
		t.Error("an agent with no measured spawn projected a price")
	}
}

func writeLedger(t *testing.T, root, bundle, body string) {
	t.Helper()
	dir := filepath.Join(stateDirOf(root), bundle)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "budget.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

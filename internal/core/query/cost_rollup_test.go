package query

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// settledReceipts is a two-finder bundle's ledger whose spend lives only in
// settled invocation receipts: one execution, two invocations, 0.15 + 0.10.
const settledReceipts = `[
  {"at":"2026-11-12T12:00:00Z","invocation_id":"e1-f1","execution_id":"e1","scope":"invocation",
   "agent":"codex","model":"gpt-5","projected_usd":0.15,"priced_by":"measured"},
  {"at":"2026-11-12T12:05:00Z","invocation_id":"e1-f2","execution_id":"e1","scope":"invocation",
   "agent":"codex","model":"gpt-5","projected_usd":0.10,"priced_by":"measured"}
]`

// receiptsOnlyBundle writes a bundle with no cost.json whose only spend is
// settled receipts.
func receiptsOnlyBundle(t *testing.T, root, bundle, ledger string) string {
	t.Helper()
	dir := filepath.Join(root, ".verdict", "state", bundle)
	writeFiles(t, dir, map[string]string{
		"PR.json":     `{"url":"https://github.com/acme/one/pull/1","number":1}`,
		"post.json":   `{"review":{"id":1},"head":"` + headA + `","posted_at":"2026-11-12T12:00:00Z"}`,
		"budget.json": ledger,
	})
	return dir
}

// TestCostReadsSettledReceiptsWithoutACostRecord pins the one cost rollup:
// a bundle whose spend only its budget.json receipts measured is priced, not
// missing, and the layer reports the same measured amount report --cost does.
func TestCostReadsSettledReceiptsWithoutACostRecord(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := receiptsOnlyBundle(t, root, "104", settledReceipts)
	view, err := newLayer(root).Cost(context.Background(), "repo")
	if err != nil {
		t.Fatal(err)
	}
	data := wireMap(t, view.Data)
	profile := asMap(t, data["cost"])
	if data["partial"] != false {
		t.Fatalf("partial = %v, want false for a receipts-only bundle (errors %v)", data["partial"], data["errors"])
	}
	if errors := asList(t, data["errors"]); len(errors) != 0 {
		t.Fatalf("errors = %v, want none", errors)
	}
	totals := asMap(t, profile["totals"])
	assertCostBucket(t, totals, []any{json.Number("0.25"), json.Number("2")},
		"measured_usd", "measured_receipts")
	rows := asList(t, profile["rows"])
	row := asMap(t, rows[0])
	if got, want := row["measured_usd"], json.Number("0.25"); got != want {
		t.Errorf("row measured_usd = %v, want %v", got, want)
	}
	// The CLI reads the same rollup; parity is the point of the shared join.
	measuredCost, _ := readcommon.CostRollup(dir).Cost.Get(readcommon.KeyMeasuredUSD)
	cli, _ := readcommon.NumVal(measuredCost)
	number, ok := totals["measured_usd"].(json.Number)
	if !ok {
		t.Fatalf("measured_usd %v is not a number", totals["measured_usd"])
	}
	query, err := number.Float64()
	if err != nil {
		t.Fatalf("measured_usd %v is not a number: %v", totals["measured_usd"], err)
	}
	if cli != query {
		t.Errorf("query measured_usd = %v, report --cost measured_usd = %v", query, cli)
	}
}

// TestCostWithoutCostOrReceiptsStaysMissing keeps the missing-record refusal
// for a bundle with neither: the receipts join must not turn absence into $0.
func TestCostWithoutCostOrReceiptsStaysMissing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := receiptsOnlyBundle(t, root, "105", `[]`)
	if _, err := os.Stat(filepath.Join(dir, "cost.json")); !os.IsNotExist(err) {
		t.Fatalf("fixture wrote cost.json (err = %v)", err)
	}
	view, err := newLayer(root).Cost(context.Background(), "repo")
	if err != nil {
		t.Fatal(err)
	}
	data := wireMap(t, view.Data)
	errors := asList(t, data["errors"])
	if data["partial"] != true || len(errors) != 1 || asMap(t, errors[0])["code"] != "missing-cost" {
		t.Fatalf("data = %v, want partial with one missing-cost error", data)
	}
}

// TestCostInventoriesTheReceiptLedger proves the file the measured total came
// from is in the source inventory: a receipts-only bundle's measured amount
// must name budget.json, its bytes, and its digest.
func TestCostInventoriesTheReceiptLedger(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	receiptsOnlyBundle(t, root, "106", settledReceipts)
	view, err := newLayer(root).Cost(context.Background(), "repo")
	if err != nil {
		t.Fatal(err)
	}
	source := sourceAt(t, view, path.Join(bundleDir("106"), "budget.json"))
	if source["bytes"] != json.Number(strconv.Itoa(len(settledReceipts))) {
		t.Errorf("budget.json bytes = %v, want %d", source["bytes"], len(settledReceipts))
	}
	if digest, ok := source["sha256"].(string); !ok || digest == "" {
		t.Errorf("budget.json carries no digest: %v", source)
	}
}

// sourceAt is the view's inventory row for one path.
func sourceAt(t *testing.T, view *View, want string) map[string]any {
	t.Helper()
	for _, entry := range asList(t, wireMap(t, view.Data)["sources"]) {
		if source := asMap(t, entry); source["path"] == want {
			return source
		}
	}
	t.Fatalf("sources lack %s", want)
	return nil
}

// TestCostRefusesAnUnreadableReceiptLedger proves a ledger that exists but
// cannot be read refuses the rollup instead of letting a readable cost.json
// pass with a total that left the receipts out.
func TestCostRefusesAnUnreadableReceiptLedger(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := receiptsOnlyBundle(t, root, "107", settledReceipts)
	writeFiles(t, dir, map[string]string{
		"cost.json": `{"runs":1,"est_usd":0.5,"by_tier":{"standard":0.5}}`,
	})
	// Over the cost-file byte cap: the file exists, so its receipts are
	// expected, and the read fails.
	writePaddedFile(t, filepath.Join(dir, "budget.json"), settledReceipts, jq.MaxCostBytes+1)
	view, err := newLayer(root).Cost(context.Background(), "repo")
	if err != nil {
		t.Fatal(err)
	}
	data := wireMap(t, view.Data)
	if data["partial"] != true {
		t.Fatalf("partial = %v, want true when the receipt ledger is unreadable (errors %v)",
			data["partial"], data["errors"])
	}
	errs := asList(t, data["errors"])
	if len(errs) == 0 || !strings.Contains(fmt.Sprint(errs), "corrupt-store") {
		t.Fatalf("errors = %v, want a corrupt-store refusal for the unreadable ledger", errs)
	}
}

// TestCostKeepsMeasuredPrecision proves a small settled amount survives into
// the machine-readable total: report --cost reports 0.00001, so a four-decimal
// round would disagree with the rollup every surface reads.
func TestCostKeepsMeasuredPrecision(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ledger := `[{"at":"2026-11-12T12:00:00Z","invocation_id":"e1-f1","execution_id":"e1",
	  "scope":"invocation","agent":"codex","model":"gpt-5","projected_usd":0.00001,"priced_by":"measured"}]`
	receiptsOnlyBundle(t, root, "108", ledger)
	view, err := newLayer(root).Cost(context.Background(), "repo")
	if err != nil {
		t.Fatal(err)
	}
	data := wireMap(t, view.Data)
	totals := asMap(t, asMap(t, data["cost"])["totals"])
	number, ok := totals["measured_usd"].(json.Number)
	if !ok || number.String() != "0.00001" {
		t.Fatalf("measured_usd = %v, want the rollup's 0.00001", totals["measured_usd"])
	}
}

// writePaddedFile writes content into a file of exactly size bytes, space
// padded: a fixture past a reader's byte cap that still names its shape.
func writePaddedFile(t *testing.T, name, content string, size int64) {
	t.Helper()
	data := make([]byte, size)
	copy(data, content)
	for i := len(content); i < len(data); i++ {
		data[i] = ' '
	}
	if err := os.WriteFile(name, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

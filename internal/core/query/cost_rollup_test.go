package query

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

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

package readcommon_test

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestCostRollupUnpricedAndModellessRecords(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStore(t, dir, map[string]string{
		"cost.json": `[{"schema_version":"1","effort":"cheap",` +
			`"models":[{"name":"m","input_tokens":100,"output_tokens":200}],` +
			`"est_usd":0.1},` +
			`{"schema_version":"1","effort":"standard"}]`,
	})
	res := readcommon.CostRollup(dir)
	for key, want := range map[string]float64{
		"runs": 2, "runs_with_cost": 1,
		"input_tokens": 100, "output_tokens": 200, "total_tokens": 300,
	} {
		if got := costNum(t, res.Cost, key); got != want {
			t.Errorf("cost.%s = %v; want %v", key, got, want)
		}
	}
	if got := costTier(t, res.Cost, "cheap", "total_tokens"); got != 300 {
		t.Errorf("cheap.total_tokens = %v; want 300", got)
	}
	if got := costTier(t, res.Cost, "standard", "total_tokens"); got != 0 {
		t.Errorf("standard.total_tokens = %v; want 0", got)
	}
	if len(res.Warns) != 0 {
		t.Errorf("warns = %v; want none", res.Warns)
	}
}

func TestCostRollupEstUSDNullWhenUnpriced(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStore(t, dir, map[string]string{
		"cost.json": `[{"schema_version":"1","effort":"cheap",` +
			`"models":[{"name":"m","input_tokens":5,"output_tokens":5}]}]`,
	})
	res := readcommon.CostRollup(dir)
	if got := costNum(t, res.Cost, "total_tokens"); got != 10 {
		t.Errorf("total_tokens = %v; want 10", got)
	}
	if v, ok := res.Cost.Get("est_usd"); !ok || v != nil {
		t.Errorf("est_usd = %v (present=%v); want a present null with no priced record", v, ok)
	}
}

func TestCostModelsNullRecordHasNoModels(t *testing.T) {
	t.Parallel()
	models, ok := readcommon.CostModels(nil)
	if !ok || len(models) != 0 {
		t.Fatalf("CostModels(nil) = %v/%v; want no models and a passing shape", models, ok)
	}
}

func TestCostRollupNullModelElement(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStore(t, dir, map[string]string{
		"cost.json": `[{"schema_version":"1","effort":"deep",` +
			`"models":[null,{"name":"m","input_tokens":3,"output_tokens":4}],` +
			`"est_usd":0.02}]`,
	})
	res := readcommon.CostRollup(dir)
	if len(res.Warns) != 0 {
		t.Fatalf("warns = %v; want none", res.Warns)
	}
	for key, want := range map[string]float64{
		"runs": 1, "runs_with_cost": 1, "input_tokens": 3,
		"output_tokens": 4, "total_tokens": 7,
	} {
		if got := costNum(t, res.Cost, key); got != want {
			t.Errorf("cost.%s = %v; want %v", key, got, want)
		}
	}
}

func TestCostRollupManifestNamedChunkOutsideTheGlob(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStore(t, dir, map[string]string{
		"chunks/manifest.json": `{"chunks":[{"name":"alpha"}]}`,
		"chunks/alpha.cost.json": `[{"schema_version":"1","effort":"cheap",` +
			`"models":[{"name":"m","input_tokens":7,"output_tokens":9}]}]`,
	})
	res := readcommon.CostRollup(dir)
	for key, want := range map[string]float64{
		"runs": 1, "runs_with_cost": 1, "input_tokens": 7,
		"output_tokens": 9, "total_tokens": 16,
	} {
		if got := costNum(t, res.Cost, key); got != want {
			t.Errorf("cost.%s = %v; want %v", key, got, want)
		}
	}
	if len(res.Warns) != 0 {
		t.Errorf("warns = %v; want none", res.Warns)
	}
}

func TestCostModelsRejectsObjectShape(t *testing.T) {
	t.Parallel()
	rec := map[string]any{"models": map[string]any{
		"m": map[string]any{"input_tokens": 5, "output_tokens": 5},
	}}
	if models, ok := readcommon.CostModels(rec); ok {
		t.Fatalf("CostModels(object) = %v/true; want the shape gate to fail", models)
	}
}

func TestCostRollupObjectModelsIsUnreadable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeStore(t, dir, map[string]string{
		"cost.json": `{"schema_version":"2","models":{"m":{"input_tokens":100}}}`,
	})
	res := readcommon.CostRollup(dir)
	if got := costNum(t, res.Cost, "total_tokens"); got != 0 {
		t.Errorf("total_tokens = %v; want 0 for unreadable spend", got)
	}
	found := false
	for _, w := range res.Warns {
		if strings.Contains(w, "unreadable") {
			found = true
		}
	}
	if !found {
		t.Errorf("warns = %v; want the unreadable-spend warning", res.Warns)
	}
}

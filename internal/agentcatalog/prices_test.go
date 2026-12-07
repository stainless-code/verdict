package agentcatalog

import (
	"strings"
	"testing"
)

// TestPricesOfCarriesOnlyTheOperatorsRows proves verdict ships no prices: an
// empty table prices nothing, and each override adds or replaces exactly its
// own model.
func TestPricesOfCarriesOnlyTheOperatorsRows(t *testing.T) {
	t.Parallel()
	empty := PricesOf(nil)
	if empty.Priced() {
		t.Error("an empty settings table reports prices")
	}
	if _, ok := empty.For("gpt-5"); ok {
		t.Error("a model no operator priced was priced from a shipped table")
	}
	prices := PricesOf(map[string]PriceOverride{
		"gpt-5": {InputUSD: "1.25", CachedInputUSD: "0.125", OutputUSD: "10"},
		"local": {InputUSD: "0", CachedInputUSD: "0", OutputUSD: "0"},
	})
	want := Price{Model: "gpt-5", InputUSD: "1.25", CachedInputUSD: "0.125", OutputUSD: "10"}
	if got, ok := prices.For("gpt-5"); !ok || got != want {
		t.Errorf("For(gpt-5) = %+v, %v; want %+v", got, ok, want)
	}
	if got, ok := prices.For("local"); !ok || got != (Price{Model: "local", InputUSD: "0", CachedInputUSD: "0", OutputUSD: "0"}) {
		t.Errorf("For(local) = %+v, %v; want the zero-rate row", got, ok)
	}
	if _, ok := prices.For("gpt-6.2-sol"); ok {
		t.Error("a model the operator did not price was priced")
	}
}

// TestModelNameShapeRefusesUnmatchableKeys pins the keys a settings price may
// carry: the name is matched exactly against what an agent reports, so a blank
// or control-bearing key prices nothing and names why.
func TestModelNameShapeRefusesUnmatchableKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		model, want string
	}{
		{model: "gpt-5"},
		{model: "provider/model:high"},
		{model: "", want: "blank"},
		{model: "   ", want: "blank"},
		{model: " gpt-5", want: "space"},
		{model: "gpt\x005", want: "control"},
		{model: strings.Repeat("x", 129), want: "longer than 128"},
	} {
		got := ModelNameShape(tc.model)
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
			t.Errorf("ModelNameShape(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
}

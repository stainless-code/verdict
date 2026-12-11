package config

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

func TestPersonalPrices(t *testing.T) { //nolint:revive // the refusal matrix reads as one assertion block
	t.Parallel()
	settings, ref := ParsePersonal([]byte(`{"spend":{"prices":{"gpt-5.2":{"input":1.25,"cached_input":0.125,"output":10},` +
		`"gpt-5.2-mini":{"input":0.25,"cached_input":0,"output":2}}}}`))
	if ref != nil {
		t.Fatalf("ParsePersonal refused: %v", ref)
	}
	want := map[string]agentcatalog.PriceOverride{
		"gpt-5.2":      {InputUSD: "1.25", CachedInputUSD: "0.125", OutputUSD: "10"},
		"gpt-5.2-mini": {InputUSD: "0.25", CachedInputUSD: "0", OutputUSD: "2"},
	}
	if len(settings.Spend.Prices) != len(want) {
		t.Fatalf("prices = %v, want %v", settings.Spend.Prices, want)
	}
	for model, price := range want {
		if got := settings.Spend.Prices[model]; got != price {
			t.Errorf("prices[%s] = %+v, want %+v", model, got, price)
		}
	}

	for _, tc := range []struct{ name, doc, want string }{
		{"negative rate", `{"prices":{"m":{"input":-1,"cached_input":0,"output":2}}}`, "$.spend.prices.m.input"},
		{"no input", `{"prices":{"m":{"cached_input":0,"output":2}}}`, "$.spend.prices.m: input is required"},
		{"string rate", `{"prices":{"m":{"input":"1","cached_input":0,"output":2}}}`, "$.spend.prices.m.input"},
		{"unknown key", `{"prices":{"m":{"input":1,"cached_input":0,"output":2,"outpt":9}}}`, "$.spend.prices.m.outpt"},
		{"zero input", `{"prices":{"m":{"input":0,"cached_input":0,"output":2}}}`, "$.spend.prices.m.input"},
		{"zero output", `{"prices":{"m":{"input":1,"cached_input":0,"output":0}}}`, "$.spend.prices.m.output"},
		{"cached over input", `{"prices":{"m":{"input":1,"cached_input":2,"output":3}}}`, "$.spend.prices.m.cached_input"},
		{"row not an object", `{"prices":{"m":1}}`, "$.spend.prices.m: want an object"},
		{"table not an object", `{"prices":[]}`, "$.spend.prices: want an object"},
	} {
		_, ref := ParsePersonal([]byte(`{"spend":` + tc.doc + `}`))
		if ref == nil || !strings.Contains(ref.Message, tc.want) {
			t.Errorf("%s: refusal = %v, want one naming %q", tc.name, ref, tc.want)
		}
	}
}

func TestPersonalPricesRefuseUnmatchableKeys(t *testing.T) { //nolint:revive // the key matrix reads as one assertion block
	t.Parallel()
	for _, model := range []string{"", " gpt-5", "gpt 5"} {
		doc := `{"spend":{"prices":{"` + model + `":{"input":1,"cached_input":0,"output":2}}}}`
		if model == "gpt 5" {
			doc = `{"spend":{"prices":{"gpt 5":{"input":1,"cached_input":0,"output":2}}}}`
		}
		_, ref := ParsePersonal([]byte(doc))
		if model == "gpt 5" {
			if ref != nil {
				t.Errorf("prices[%q] refused: %v", model, ref)
			}
			continue
		}
		if ref == nil || !strings.Contains(ref.Message, "spend.prices") {
			t.Errorf("prices[%q]: refusal = %v, want one naming the price table", model, ref)
		}
	}
}

package agentcatalog

// Price is one model's price in USD per million tokens, as the operator set
// it: a token-only CLI's usage is priced from it and labeled tokens, never as
// the CLI's own cost.
type Price struct {
	Model          string
	InputUSD       string
	CachedInputUSD string
	OutputUSD      string
}

// PriceOverride is one model's three rates, as the settings file states them.
type PriceOverride struct {
	InputUSD       string
	CachedInputUSD string
	OutputUSD      string
}

// Prices is the operator's price table. Verdict ships no prices of its own:
// a CLI that reports its cost needs none, and a CLI that reports only token
// usage is priced only for a model the operator priced here.
type Prices struct {
	rows map[string]Price
}

// PricesOf is the table the settings file's overrides build.
func PricesOf(overrides map[string]PriceOverride) Prices {
	rows := make(map[string]Price, len(overrides))
	for model, o := range overrides {
		rows[model] = Price{
			Model: model, InputUSD: o.InputUSD, CachedInputUSD: o.CachedInputUSD, OutputUSD: o.OutputUSD,
		}
	}
	return Prices{rows: rows}
}

// For is the table's price for one model, exact name only.
func (p Prices) For(model string) (Price, bool) {
	price, ok := p.rows[model]
	return price, ok
}

// Priced reports whether the table carries any model at all.
func (p Prices) Priced() bool { return len(p.rows) > 0 }

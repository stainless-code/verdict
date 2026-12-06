---
"@stainless-code/verdict": patch
---

Verdict no longer ships a built-in price table, and every cost surface reads one
rollup. Prices now come from what an agent CLI reports for itself — `claude`,
`opencode`, and `pi` now reports its cost, because a measuring launch asks it for
its JSON event stream — or from prices you set yourself:

```json
{
  "spend": {
    "prices": {
      "gpt-5.2": { "input": 1.25, "cached_input": 0.125, "output": 10 }
    }
  }
}
```

Rates are USD per million tokens, `cached_input` may not exceed `input`, and a
model name no CLI can report is refused rather than stored. `loop --max-cost-usd`
and a `run` whose monthly ceiling requires a known estimate now refuse an
unpriceable spend before the first spawn — naming the exact settings row to add —
instead of stopping after the round that spent it; `codex` is priceable again as
soon as you price the model it runs. Without a cap an unpriced launch still runs,
records the token usage it reported, and its cost reads unpriced instead of a
number nothing could justify. The built-in table, its dated `as-of` staleness
warning, and the per-model repair hint that pointed at them are gone: a price you
did not set no longer counts, and an unknown price never counts as $0.

`query-cost` and `verdict://cost` now read the same `budget.json` receipt join as
`report --cost`, so a two-finder bundle whose spend only settled receipts recorded
is priced by every surface (`measured_usd`, `measured_receipts`) instead of
reporting `missing-cost` and `partial`.

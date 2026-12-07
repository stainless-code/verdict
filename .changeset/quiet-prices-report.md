---
"@stainless-code/verdict": minor
---

Breaking: verdict no longer ships a built-in price table. With codex,
`loop --max-cost-usd`, and `run` under a monthly ceiling with
`require_known_estimate`, now need `spend.prices` in settings for the model that
runs. A price now comes from what an agent CLI reports for itself — `claude`,
`opencode`, and `pi`, which reports one because a measuring launch asks it for its
JSON event stream — or from prices you set yourself:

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
model name no CLI could report — blank, edge-padded, control-bearing, or
over-long — is refused rather than stored. `loop --max-cost-usd` and a `run`
whose monthly ceiling requires a known estimate now refuse an unpriceable spend
before the first spawn, naming the exact settings row to add, instead of stopping
after the round that spent it; `codex` is priceable again as soon as you price
the model it runs, a local or non-OpenAI one included (an `--oss` or
`--local-provider` run must name it with `-m`). Without a cap an unpriced
launch still runs, and its cost reads unpriced — a warning naming the settings row
— instead of a number nothing could justify. The built-in table, its dated `as-of`
staleness warning, and the per-model repair hint that pointed at them are gone: a
price you did not set no longer counts, and an unknown price never counts as $0.

`pi` is measured like `claude` and `opencode`, including the summarization call it
bills when it compacts the conversation. A call reported at zero cost leaves the
run unpriced rather than partly free, and a stream that ended in an `error`, `aborted`, or
`length` stop is the failed agent it is, not a clean round: pi's JSON mode reports
a failed response in the stream instead of exiting nonzero, so verdict reads the
stream's verdict and refuses before a review is salvaged from messages that
failure never completed.

Every cost surface now reads one rollup: `query-cost` and `verdict://cost` read the same `budget.json` receipt join as
`report --cost`, so a two-finder bundle whose spend only settled receipts recorded
is priced by every surface (`measured_usd` and `measured_receipts` on the totals
and the repo/week rows; a `by: model` grouping carries them on the totals only)
instead of reporting `missing-cost` and `partial`.

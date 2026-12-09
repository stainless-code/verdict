---
"@stainless-code/verdict": minor
---

verdict no longer ships a built-in price table. A price now comes from what an agent CLI reports about itself, or from prices you set. `claude`, `opencode` and `pi` report their own cost. `codex` reports only token usage, so its spend is priced only from `spend.prices` in your settings:

```json
{
  "spend": {
    "prices": {
      "gpt-5.2": { "input": 1.25, "cached_input": 0.125, "output": 10 }
    }
  }
}
```

Rates are USD per million tokens, and `cached_input` may not exceed `input`. A model name no CLI could report (blank, edge-padded, control-bearing, or over-long) is refused rather than stored. The built-in table, its dated `as-of` staleness warning, and the per-model repair hint that pointed at them are gone. A price you did not set no longer counts, and an unknown price never counts as $0.

**Breaking:**

- Under a cost cap, a launch verdict cannot price is refused `budget-unpriceable` before the first spawn, naming the settings row to add. That covers `loop --max-cost-usd`, and `run` when your monthly ceiling sets `require_known_estimate` (`--consent-over-budget` accepts it for one run). A launch is unpriceable when it is `codex` on a model with no `spend.prices` row, a local or non-OpenAI model included (an `--oss` or `--local-provider` run must name it with `-m`); when its CLI reports neither cost nor token usage, which holds for every shipped agent except `claude`, `codex`, `opencode` and `pi`; or when your `--` arguments choose the output format. _Migrate:_ price the model `codex` runs under `spend.prices`; if your `--` arguments choose the output format (`--json` for `codex`), remove that flag so verdict can request the output it measures; or drop the cap.
- Without a cap, an unpriced launch still runs and its cost reads unpriced instead of a number nothing could justify. When verdict measures the launch, a warning for `codex` names the settings row to add; it does not measure one whose `--` arguments choose the output format.

`pi` is measured like `claude` and `opencode`, including the summarization call it bills when it compacts the conversation. A call reported at zero cost leaves the run unpriced rather than partly free. A stream that ends in an `error`, `aborted`, or `length` stop is a failed agent, not a clean round: pi's JSON mode reports a failed response in the stream instead of exiting nonzero, so verdict reads the stream's verdict and refuses before a review is salvaged from messages that failure never completed.

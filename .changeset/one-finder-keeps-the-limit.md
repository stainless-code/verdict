---
"@stainless-code/verdict": minor
---

A review with one finder is now held to your spend limits, and records what it cost. Until now `verdict run` with `--finders 1`, `--budget light` or a configured `finders: 1` checked neither `monthly_budget_usd` nor `require_known_estimate` and left no receipt, so a review started although the month's limit was already spent, and `report --cost` said `cost: unrecorded`.

What to change: if you set one of these limits, a review with one finder can now refuse, in CI too: `spend-capped` when the month's recorded spend is over the limit, `budget-unknown` with `require_known_estimate`. Raise the limit, or pass `--consent-over-budget` to that run. If you read the agent's raw output, note that `claude`, `codex`, `opencode` and `pi` now answer a review with one finder in the JSON that carries their cost, as they did with two. `.run.out` holds it as it came; error messages and `output_tail` in `launcher.json` show the agent's text. To keep the plain output, pass the agent's own option after `--` (`-- --output-format text`); that run then records no cost.

- A run in which one agent did not say what it cost keeps the cost of the others. It used to drop them, so after `--resume` the recorded cost was too low. `report --cost` says `at least`, and the JSON has `measured_partial_receipts`.
- With a monthly limit, `run` says before it starts an agent whose cost it cannot read that the run will not count toward the limit.
- A monthly limit in your own settings also holds for a review whose fetched files carry no settings.

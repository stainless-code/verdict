---
"@stainless-code/verdict": minor
---

**Breaking:** a review with one finder is now held to your spend limits, and records what it cost. Until now `verdict run` with `--finders 1`, `--budget light`, a configured `finders: 1`, or a small change under `--budget auto` checked neither `monthly_budget_usd` nor `require_known_estimate` and left no receipt, so a review started although the month's limit was already spent, and `report --cost` said `cost: unrecorded`.

What to change: if you set one of these limits, a review with one finder can now refuse, in CI too: `spend-capped` when the month's recorded spend is over the limit, `budget-unknown` or `budget-unpriceable` with `require_known_estimate`. For `spend-capped`, pass `--consent-over-budget` to that run, or raise the limit: your own, then fetch again and run, because a review keeps the limit of its `fetch`; the repository's on the base branch first, because a review reads it from the commit it starts at. The messages say so now. For the other two a higher limit does not help: `run` never has an estimate, so with `require_known_estimate` every run needs `--consent-over-budget`, or turn that setting off and fetch again. `budget_usd` now also sees reviews with one finder: the next `fetch` estimates from what they cost, and can refuse where it had nothing to go by. Without any limit nothing refuses that did not before. If you read the agent's raw output in `.run.out`, note that `claude`, `codex`, `opencode` and `pi` now answer a review with one finder in the JSON that carries their cost, as they did with two. The file holds it as it came; error messages and `output_tail` in `launcher.json` show the agent's text. To keep the plain output, pass the agent's own option after `--` (`-- --output-format text`); that run then records no cost.

- A run in which one agent did not say what it cost keeps the cost of the others. It used to drop them, so after `--resume` the recorded cost was too low. `report --cost` says `at least`, and the JSON has `measured_partial_receipts`.
- With a monthly limit, `run` says before it starts an agent whose cost it cannot read that the run will not count toward the limit.
- A monthly limit in your own settings also holds for a review whose fetched files carry no settings.
- A review with one finder counts once, at the larger amount, when its agent or you also wrote a `cost.json` for it.
- When an agent fails, `verdict run` shows both its answer and the reason it printed, with one finder and with two. Tokens and passwords are redacted there also where they stand inside JSON, and now in `output_tail` too.
- An agent whose failing answer mentions `unknown option --output-format` is no longer started, and paid, a second time.
- The VS Code extension asks for your consent when `run` refuses a review on cost, as it did for `fetch`. A refusal because of an unknown cost also says when the monthly limit is already over, because one consent lifts both.

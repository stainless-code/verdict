---
"@stainless-code/verdict": minor
---

`verdict run --max-cost-usd <usd>` stops a review once it has cost that much, all its launches together. It checks before each launch, and starts none that could not end with what is left. `claude` also stops inside a launch, after the answer that crosses the amount, so a run can cost more than the limit. Two reviewers start with half each. When the limit ends a run, it refuses `run-cost-limit` and says what the run cost, what is missing and how to go on. With two finders a finished reviewer is kept, and `--resume` starts only the rest. There is no limit unless you pass one. The Action takes it as `max-cost-usd`.

A monthly limit in verdict cannot hold in CI, because each job starts without the costs of the others. `run` now warns when it meets such a limit there. The CI files from `init --ci` and its `next:` line say what does hold: a spend limit on the key, at your provider. The docs link to those pages.

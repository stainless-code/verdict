---
"@stainless-code/verdict": minor
---

Your monthly limit now holds for all your repositories together.

`spend.monthly_budget_usd` in the operator settings was held against what a single checkout had recorded, so with five repositories you could spend five times as much, and a second clone or worktree began at zero. It now counts everything you review on this computer in the month. The limit a repository sets for itself, `defaults.monthly_budget_usd`, counts that repository alone, in all its clones and worktrees. The first one reached stops a run, and the message names the sum and the repositories that cost most.

`run` and `loop` keep each cost in your state folder (`~/.local/state/verdict/spend/`), with and without a limit, so it still counts after you delete a clone. A review that is at work counts with its `--max-cost-usd` or with what reviews in its repository usually cost, so two at the same time cannot both slip under the limit.

**What to check:** if you set a limit for each repository in mind, raise it: it is reached sooner now. We chose this reading because the other mistake is worse: a limit you took for a total would let you overspend without a word. The first month's sum can be too low, since what you spent elsewhere is found only when verdict runs there.

`report --cost` shows both sums beside their limits, and the JSON has `mtd.repository_usd`. `known_usd` there is now the sum of all your repositories. What colleagues spend, or you on another computer, still does not count: set a limit at your provider for that.

---
"@stainless-code/verdict": minor
---

Your monthly limit now holds for all your repositories together.

`spend.monthly_budget_usd` in the operator settings was held against what a single checkout had recorded, so with five repositories you could spend five times as much, and a second clone or worktree began at zero. It now counts everything you review on this computer in the month. The limit a repository sets for itself, `defaults.monthly_budget_usd`, counts that repository alone, in all its clones and worktrees. The first one reached stops a run, and the message names the sum and the repositories that cost most.

`run`, `loop`, `drain`, `demo` and `backtest replay` stop at these limits, and keep what their agents cost in your state folder (`~/.local/state/verdict/spend/`), with and without a limit. So it still counts after you delete a clone. While a review is at work, its `--max-cost-usd` is held for it, or else what reviews in its repository usually cost, and a refusal says so. If there is neither, as in the first review of a repository, nothing is held: two such reviews at the same time can go over the limit together. Without any limit, a file there that is damaged or cannot be written never stops a review.

**What to check:** if you set a limit for each repository in mind, raise it: it is reached sooner now. We chose this reading because the other mistake is worse: a limit you took for a total would let you overspend without a word. The sum can be too low in the first month, and for as long as you also use an older version, for example in another project: what that one spends is found only when this version runs there.

`report --cost` shows both sums beside their limits, and the JSON has `mtd.repository_usd`. `known_usd` there is now the sum of all your repositories, and `held_usd` is what reviews at work, or killed ones, may still cost. What colleagues spend, or you on another computer, still does not count: set a limit at your provider for that.

---
"@stainless-code/verdict": patch
---

`backtest replay --budget-usd` now holds for agents that say what they cost in their output, as `claude` does.

`replay` counted only the estimate that an agent writes into `cost.json`. Without one it printed the cost as `unknown`, and the limit never stopped the run. Now it counts what verdict measured, as the monthly limits do, and includes reviews that failed.

The manual now also says that `demo`, `drain`, `loop` and `backtest replay` stop at your monthly limit. They already did.

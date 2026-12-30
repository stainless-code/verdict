---
"@stainless-code/verdict": minor
---

**Breaking:** the CI files `verdict init --ci` writes and the GitHub Action stop a merge from an open `important` finding on. Before, only `critical` stopped it. The CI file you already have stays as it is; to switch, change one line in its merge gate step to `--max-severity important --require-head --live auto`. The gate that `verdict serve` and `verdict dashboard` show stops from `important` on too, and says so; `--check critical` shows the old one. To keep the old limit with the Action, set its new input `max-severity: critical`.

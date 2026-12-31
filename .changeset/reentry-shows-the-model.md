---
"@stainless-code/verdict": patch
---

The `re-enter:` line after a refused `verdict run` now shows the model you passed after `--` (`-- --model sonnet`) and the `--max-turns`, `--max-budget-usd` and `--max-cost` limits, so you can run it as printed. It hid every value there. Any other option's value stays hidden, and so does a value that is not shaped like a model name or a number, or that your environment holds as a secret.

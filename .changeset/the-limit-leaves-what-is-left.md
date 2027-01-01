---
"@stainless-code/verdict": patch
---

With `run --max-cost-usd` and two reviewers, one that ended at its limit no longer holds back half of what is left.

It starts nothing more, but until it had wound up, `run` still counted it as one that may. A reviewer that started in that moment got half of the rest instead of all of it, and could end at its own limit too early. The limit itself was kept.

---
"@stainless-code/verdict": minor
---

A finding whose severity the review left out counts as `important` in `gate`, also with `--max-risk`, in `ready`, `post --approve`, `loop` and the `block_clauses` of a policy. Before, it never stopped a merge, however bad it was. `run` and `record` refuse such a finding, but a review that is only posted could carry one.

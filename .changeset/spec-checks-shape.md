---
"@stainless-code/verdict": patch
---

A finder on a bundle without a spec is told to leave `spec_checks` out. It was offered the key without its shape, and a wrong guess at `evidence` could use up the repair rounds and end the whole run with `bad-review-input`. The first repair request for missing `evidence` now shows the shape, `{path, line, quote}`.

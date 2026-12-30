---
"@stainless-code/verdict": patch
---

`spec_checks` in a review of a change without a spec count for nothing, and a finder is told to leave them out. It was offered the key without its shape, and a wrong guess at `evidence` could use up the repair rounds and end the whole run with `bad-review-input`; one it judged `violated` failed the gate. With a spec, the prompt shows the whole `evidence` object. The first repair request for missing `evidence` now shows the shape, `{path, line, quote}`.

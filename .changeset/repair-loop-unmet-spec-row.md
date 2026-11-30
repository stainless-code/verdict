---
"@stainless-code/verdict": patch
---

A run whose repair rounds end on a review whose only remaining error is a spec row the review graded `unmet` now hands that review off — with one warning naming the row — instead of crashing: the receipt calls its evidence sufficient, so `record` records it. With `--require-coverage`, a review that also lacks the coverage attestation refuses `coverage-incomplete` at every `--rounds` value, as `record --require-coverage` does.

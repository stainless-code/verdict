---
"@stainless-code/verdict": patch
---

A run whose repair rounds end on a review whose only remaining error is a spec row the review graded `unmet` now hands that review off instead of crashing, with a warning that names the row: with one finder it says `record` records the review and withholds approval, and with two it names the finder (`x-finder-1` or `x-finder-2`) and says the review goes to the union. With `--require-coverage`, a review that also lacks the coverage attestation refuses `coverage-incomplete` at every `--rounds` value, as `record --require-coverage` does.

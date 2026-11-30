---
"@stainless-code/verdict": patch
---

A run whose repair rounds end on a review whose only remaining error is a spec row the review graded `unmet` now hands that review off instead of crashing: the receipt calls its evidence sufficient, so `record` records it. With `--require-coverage`, a coverage gap beside such a review still refuses `coverage-incomplete`, as before.

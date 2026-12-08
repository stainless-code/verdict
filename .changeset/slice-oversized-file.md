---
"@stainless-code/verdict": minor
---

`fetch --chunk` and `fetch-local --chunk` now review a single file that is over the diff cap, as line-range slices cut between hunks, instead of refusing it. Findings keep the file's own line numbers, each slice is listed in `toc.txt` and the chunk manifest, and a review must attest every slice. Without `--chunk`, the `diff-too-large` refusal offers it as the next step. A file with one line larger than the cap still refuses, unless a privacy exclusion already keeps it out of the review.

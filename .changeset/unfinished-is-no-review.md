---
"@stainless-code/verdict": patch
---

A reviewer that did not finish no longer counts as a review.

An agent writes `review.json` early and adds to it while it works. If it then failed, ran past `--timeout` or was killed, `verdict run` refused, but the file stayed, and `verdict record`, `gate` and `post --approve --bind` took it for a finished review. A file without findings could become an approval. This concerns reviews with one reviewer in 0.11.0 and before; with two, the review was already refused.

`run` now marks the review as unfinished before the agent starts and removes the mark only when the agent has ended well. Until then `record` and `post` refuse with `review-unfinished`, also with `--force`, `gate` fails with exit 1 and says why on its `evidence` line (with nothing recorded yet it refuses `missing-findings`, exit 3, as before, and names the unfinished review), and `ready` blocks where an earlier review of the same head is recorded. That also holds for an earlier review in the same file when the next run fails: nothing shows that it was finished. The file stays for you to read. To go on, run the review again. To write it yourself instead, delete `review.json` and `review.unfinished.json` from the bundle first.

A review left by a run that failed before this update still counts, because nothing marks it. Run such a review again, and check any approval or passed gate that followed a failed run.

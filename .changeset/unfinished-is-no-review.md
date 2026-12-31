---
"@stainless-code/verdict": patch
---

A reviewer that did not finish no longer counts as a review.

An agent writes `review.json` early and adds to it while it works. If it then failed, ran past `--timeout` or was killed, `verdict run` refused, but the file stayed, and `verdict record`, `gate` and `post --approve --bind` took it for a finished review. A file without findings could become an approval. This concerns reviews with one reviewer in 0.11.0 and before; with two, the review was already refused.

`run` now marks the review as unfinished before the agent starts and removes the mark only when the agent has ended well. Until then `record` and `post` refuse with `review-unfinished`, also with `--force`, `gate` fails with exit 1 and says why on its `evidence` line, and `ready` blocks. The file stays for you to read. To go on, run the review again. To write it yourself instead, delete `review.json` and `review.unfinished.json` from the bundle first.

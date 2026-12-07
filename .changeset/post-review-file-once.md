---
"@stainless-code/verdict": patch
---

`post --review-file` now reads the file once, so a pipe such as `<(cmd)` works on a recorded or chunked bundle instead of hanging or refusing `record-stale`. The bundle's own `review.json` is recognised however you spell its path, so a swapped-in FIFO cannot hang `post`. When `serve` reports `post-timeout` or `canceled` for a failed submit, the message now keeps what `post` reported.

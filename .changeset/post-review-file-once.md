---
"@stainless-code/verdict": patch
---

`post --review-file` now reads the file once, so a pipe such as `<(cmd)` works on a recorded or chunked bundle instead of hanging or refusing `record-stale`. The bundle's own `review.json` is recognised however you spell its path, so a swapped-in FIFO cannot hang `post`. `serve` now reports `post-timeout` or `canceled` for a failed submit only when its deadline or shutdown is what stopped the post, in a command or in a wait before a retry, and the message keeps what `post` reported. A host failure of its own that lands at the same moment stays `post-failed`.

---
"@stainless-code/verdict": minor
---

**Breaking:** `fetch-local --range` with a single commit refuses with `bad-range` and exit 1. With one commit instead of two ends, it compared that commit with the files on disk and called the result a range; on the newest commit that was an empty review. It also exited 0, so a job that passes one commit stayed green and now fails. The message gives the two commands you can mean: one for that commit alone, one for everything after it. In a shallow clone it says how to fetch the commit before.

---
"@stainless-code/verdict": patch
---

`fetch-local --range <commit>` no longer reviews something nobody asked for. With one commit instead of two ends, it compared that commit with the files on disk and called the result a range; on the newest commit that was an empty review. This is a change for a job that passes one commit: it exited 0 and now exits 1. `fetch-local` refuses with `bad-range` and gives the two commands you can mean: that commit alone, or everything after it. In a shallow clone it says how to fetch the commit before.

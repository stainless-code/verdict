---
"@stainless-code/verdict": patch
---

`fetch-local --staged` reads its diff, file list and statistics from the index as it was when the run began. A `git add` made while it ran could reach some of them and not others.

It also refuses `conflicted-tree` when the index has unmerged paths, instead of reading the index live, and it works in a repository with no commit that uses SHA-256 object ids.

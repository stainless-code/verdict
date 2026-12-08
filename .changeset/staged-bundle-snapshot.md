---
"@stainless-code/verdict": patch
---

`fetch-local --staged` reads its diff, file list and statistics from the index as it was when the run began. A `git add` made while it ran could reach some of them and not others.

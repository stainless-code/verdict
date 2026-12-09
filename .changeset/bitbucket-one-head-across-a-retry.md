---
"@stainless-code/verdict": patch
---

A Bitbucket `post` now refuses, before writing anything, when the bundle's head and the host's head are spelled differently on the read that finds what already landed or on the write: one abbreviated and one in full. That happens when the commit lookup that names the full head answers once and fails the next time, or the bundle was fetched while it failed. Re-fetch, then re-run. Nothing is matched on a hash prefix, so a retry can no longer post an inline comment that was already accepted. A comment post on a bundle that recorded the head in full now refuses while the host's head cannot be resolved, where it used to proceed.

---
"@stainless-code/verdict": patch
---

On Bitbucket Cloud, `ready`, `pr-wait`, `calibrate`, `threads resolve` and `drain --post` replies now work, and `post` rechecks open threads before an approval the way the other hosts do.

Behaviour changes to check before upgrading:

- Bitbucket shortens a pull request's head, and verdict no longer compares a shortened hash. `fetch` records the full hash, and `post` refuses an approval when the live head cannot be resolved to a full hash or no longer matches it. Re-fetch a Bitbucket bundle fetched before this release before approving from it. A comment post is not affected.
- `ready` blocks when Bitbucket cannot say whether the branch merges cleanly, or cannot be read for CI, and says which.
- `fetch` refuses a Bitbucket answer that names no state or head commit. `threads` keeps the previous feed when a comment page cannot be read, and `fetch` marks a capture truncated with a warning. A page whose `next` is present but not a URL, or whose rows are not objects, counts as unreadable.
- A Bitbucket comment whose `resolution` is not an object now counts as open instead of resolved.
- A comment id or pull request number that is not a plain number now refuses before any credential is used.
- `calibrate --reactions` on Bitbucket refuses and says the host has no reactions API.

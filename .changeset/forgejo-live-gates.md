---
"@stainless-code/verdict": patch
---

On Forgejo, `ready`, `pr-wait`, `calibrate` (with `--reactions`) and `drain --post` replies now work, and `post` rechecks open threads before an approval the way the other hosts do. Forgejo has no resolve call, so `threads resolve` still refuses and a drained withdrawal ends at the reply.

Behaviour changes to check before upgrading:

- `ready` blocks when Forgejo says a pull request that is not a draft does not merge, because the host answers the same way for a conflict, a conflict check still running, and a failed check. It also blocks when CI cannot be read, and says which.
- A Forgejo `warning` commit status counts as failing. A status state the host does not define makes the CI read unknown instead of passing.
- A Forgejo commit with no status reads as no CI blocker in `ready` and as not finished in `pr-wait`, never as passed.
- A Forgejo list read that fails, is cut short, answers fewer rows than its `X-Total-Count`, or has no total where one is required now refuses instead of reading as a shorter list.
- `post` finds its summary comment with one read of the pull request's comments instead of paging.
- A Forgejo owner or repository named `pulls` now works for status, comment and reaction reads. A Forgejo thread whose resolver names no user counts as open instead of resolved.
- A comment id, review id, or commit that is not a plain number or a whole commit id now refuses before any credential is used.
- A host that refuses a Forgejo request through a proxy is no longer masked by the proxy's own `200`: `post`, `ready`, and `pr-wait` read the host's answer, not the tunnel's.
- The README and help text now list every host that posts, including Bitbucket and Azure DevOps.

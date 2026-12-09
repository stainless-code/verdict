---
"@stainless-code/verdict": patch
---

`ready`, `pr-wait`, `gate`, `calibrate` and an approving `post` now read and count review threads the same way. On GitHub, `ready`, `gate`, `calibrate` and the approval check used to see only the first 100 threads of a pull request; they now see all of them. A thread list that fails or comes back cut short is an error, never a shorter count.

Behaviour changes to check before upgrading:

- `ready` no longer treats CI checks it could not read as passing. It adds a `signal-unknown` blocker, and recommends `wait` when nothing there is the author's to fix.
- `ready` and an approving `post` can block a GitHub pull request with more than 100 threads where they passed before.
- `gate`'s live-thread check on GitLab, Forgejo, Bitbucket and Azure DevOps no longer counts general comments or review summaries as open threads.
- On Bitbucket and Azure DevOps, `threads.json` now carries an `author_id` on each thread and comment.

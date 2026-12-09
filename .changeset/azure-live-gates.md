---
"@stainless-code/verdict": patch
---

On Azure DevOps, `ready`, `pr-wait`, `calibrate`, `threads resolve` and `drain --post` replies now work, and `init --ci forgejo` now writes the readiness step the GitHub workflow has.

Behaviour changes to check before upgrading:

- Every blocking policy on an Azure pull request counts as CI, except the minimum-reviewer, required-reviewer, work-item-link and merge-strategy policies. A policy type verdict does not recognise counts, so it can fail a pull request but never pass one silently.
- An approved Build policy only counts as passing when a status for the newest iteration vouches for the head. A repository whose only CI is a Build policy reads as unknown in `ready` until it posts a status.
- `ready` treats a pull request whose head is not the newest iteration, or whose merge status is still queued, as unknown rather than passing, and blocks as `signal-unknown`.
- `threads resolve` on Azure sets the thread to `fixed` and reads the answer back. Reviewers and authors are matched by account id, never by display name, and an empty id on either side refuses.
- `calibrate --reactions` on Azure counts a thread root's likes and nothing else.
- Azure reads that are capped, truncated, or not in the expected shape now fail instead of reading as a smaller list. `threads` keeps the previous feed and `fetch` marks a capture truncated with a warning. A thread list whose `count` disagrees with its rows counts as unreadable.
- An Azure pull request answer with no draft flag, a status with no positive id, and an iteration list that repeats an id are unreadable rather than read with a default. A whole answer of exactly 100 policy evaluations is accepted.
- `pr-wait` on Azure now sees a reply that was deleted, and the `fetch` and `threads` thread reads check the host's own thread count the way the live reads do.
- The review prompts' host lists are corrected for Forgejo and Azure together, so the prompt hash and run ids change once.

---
"@stainless-code/verdict": patch
---

A review that is in the bundle when you fetch another state of the change no longer counts for the new one.

`verdict fetch` and `fetch-local` replaced the diff of a bundle but left its `review.json`. When a new commit kept the hunks and the quoted lines, `record` took the review of the state before for the new one, `gate --require-head` passed, and `post` could approve it without a review of the new commit. This concerned reviews written by hand as well as those of `run`.

A fetch now moves the review to `x-superseded/` in the bundle before it writes anything, and says where. If the bundle ends up with the same head and diff, the review comes back; that also holds after a fetch that failed in between, and after a force-push back to an earlier head. `record` and `post` refuse `missing-review-file` where only an earlier review exists, and name it. Findings that were recorded stay as they are.

A bundle whose latest fetch was killed or failed halfway may hold parts of two states: `run`, `record` and `post` refuse `missing-bundle` until you fetch it again. A review whose bundle is fetched again while its agent is at work ends with `stale-review-artifact`. `fetch`, `record` and `post` no longer work on one bundle at the same time: each waits up to five seconds for the other, then refuses `store-busy`. The `fetch` tools of the MCP server return their warnings now.

Smaller gaps around unfinished reviews are closed too: only one `verdict run` at a time reviews a bundle, a second one refuses `store-busy`; `record`, `post` and `report --compare` look for the mark after they have read the review, so a run that starts in between cannot slip its draft through; and after a run that wrote nothing they name the unfinished review instead of the missing file.

When both reviewers of a run failed, `gate` told you to fix a `review.json` that was not there, and `record` to fetch first. Both now name the run that failed and its way on: the same `verdict run` with `--resume`, or without it where the bundle has changed since.

A bundle that an earlier version already fetched over an older review looks like any other. If you are not sure that you ran or wrote a review after your last fetch, do it again before you approve.

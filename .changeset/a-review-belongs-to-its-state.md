---
"@stainless-code/verdict": patch
---

A review counts only for the state of the change it was written for.

`verdict fetch` and `fetch-local` replaced the diff of a bundle but left its `review.json`. When a new commit kept the hunks and the quoted lines, `record` took the review of the state before for the new one, `gate --require-head` passed, and `post` could approve it without a review of the new commit.

A fetch that brings another state, a new head or another diff, now moves the earlier review to `x-superseded/` in the bundle and says where. `record` and `post` then refuse `missing-review-file` and name that place. Fetching the same state again keeps the review, and findings that were recorded stay as they are. A review whose bundle is fetched again while its agent is at work ends with `stale-review-artifact`, and so does a `record` that a fetch overtakes while it reads. Two fetches of the same bundle no longer run at the same time: the second waits, and refuses `store-busy` after five seconds.

Smaller gaps around unfinished reviews are closed too: only one `verdict run` at a time reviews a bundle, a second one refuses `store-busy`; `record`, `post` and `report --compare` look for the mark after they have read the review, so a run that starts in between cannot slip its draft through; and after a run that wrote nothing they name the unfinished review instead of the missing file.

A bundle that an earlier version already fetched over an older review looks like any other. If you are not sure that you ran or wrote a review after your last fetch, do it again before you approve.

---
"@stainless-code/verdict": patch
---

A review gets a second chance when an agent ended without writing its answer. Verdict launches that reviewer once more, a finder or a cross-checker alike, and says so in a warning. The review fails only when the second launch leaves no answer either. Until now the first such slip ended in `no-review-artifact` or an incomplete execution, and you had to start it again. Both launches count toward your spend, and under a monthly limit the second one starts only while the month has room; otherwise the review ends with `spend-capped`, which says how to go on. An agent that failed, or wrote a file with mistakes, is not launched again for this: the repair rounds take care of the second.

When both launches end without the file, also when an older one is still there, the error says what the agent was refused, for example a write to a path it mistyped, next to its last words (`claude` reports this).

Review launches of `claude` now set `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`. The notes folder it names after each review's temporary copy led it to mistype the copy's path. If you point `autoMemoryDirectory` at a folder of your own, reviews no longer read those notes; your own sessions still do.

`verdict loop` now counts what a launch cost before it starts the next one of the same review, for this second launch and for repair rounds. A monthly limit or `--max-cost-usd` that the first launch used up was checked only after the whole review.

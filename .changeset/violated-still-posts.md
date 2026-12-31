---
"@stainless-code/verdict": patch
---

In CI, a pull request that does not meet a point of its issue gets its review again.

With two reviewers, the default in the CI file and the Action, `verdict run` ended with exit 1 and `review-insufficient` as soon as one of them called a point `violated` without a confirmed finding for it. The job stopped before it posted the review: the check was red, and the pull request did not say why.

`run` now ends with 0 for such a review, also when other points are `unmet`, and names the first 10 of these points in warnings, the ones called `unmet` as well. For more it gives their number. With one reviewer it ended with 0 before, too. The no stays where it was: `gate` fails on the point, `ready` says no, and `post` publishes a comment. With two reviewers, `post --approve` refuses a `violated` point, with `--force` too. Every other `review-insufficient` still ends with 1.

If a script of yours takes the exit code of `verdict run` for an approval, change it: 0 says that there is a review, not that the change is fine. `post` or `record` the review, then ask `verdict gate`.

---
"@stainless-code/verdict": minor
---

A review that says a point of the issue is not met no longer ends in a yes. Before, a review that was only posted, without `record`, could pass `gate` over such a point, because `post.json` did not hold the points. That is how the CI files `verdict init` writes work, with one reviewer and with two.

`gate` now judges one review, the newest one of the head. It used to take the coverage or the risk from an older review when the newest one had none. It reads a stored review that lacks the points, holds something it cannot read, or is cut in half as unknown and never as all met. `serve` and the dashboard ask for the coverage too, so their PASS means the same.

`ready` says no wherever `gate` does for the same head at `important`. `ready --check` only says whether a review may start, and says so: what the last review found never stops the next one.

`post --approve` refuses while a point of the issue is not met. `--force` approves anyway, and the posted text and `post.json` name the point. It does not get past a point that one of two reviewers calls violated when no confirmed finding backs it: change the code or correct the point, then review again.

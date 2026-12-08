---
"@stainless-code/verdict": patch
---

Reporting a review without posting it is now checked like a posted one. The agent writes `review.json`, `verdict record` checks and stores it, and `verdict report` renders the Markdown; nothing is published. `record`, including `--dry-run`, now works on GitHub pull request bundles, which it used to refuse with `not-local`; a later `post` publishes the recorded decision, and refuses `record-stale` if the review, diff, or head changed after the record. The `--force` hint from `verdict skill install` and `uninstall` now repeats the command you ran, with its `--agent`, `--dir`, or `--detect`.

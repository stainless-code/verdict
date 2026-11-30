---
"@stainless-code/verdict": patch
---

The `try:` hint on `agent-failed` and `no-review-artifact` now names only flags and files the verb you ran has. `drain` points at `launcher.json` and `drain.replies.json` instead of `--print` and `review.json`; `demo` says its `launcher.json` is kept only with `--keep` and no longer suggests passing agent arguments; `run` says to add `--finders 1` to `--print` and where two finders record `launcher.json`.

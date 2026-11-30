---
"@stainless-code/verdict": patch
---

A refusal's `try:` hint now names only flags and files the verb you ran has. On `agent-failed` and `no-review-artifact`, `drain` points at `launcher.json` and `drain.replies.json` instead of `--print` and `review.json`, `demo` says its `launcher.json` is kept only with `--keep`, and `run` says to add `--finders 1` to `--print` and where two finders record `launcher.json`. `demo` no longer tells you to pass agent arguments, `--rounds`, a range flag, or a sandbox opt-out it does not take, or to edit a bundle file it has removed. `drain` no longer points at `review.json`, personal agents, a sandbox opt-out, or a secret override it does not have, and `run` and `loop` no longer offer `--provider` after a URL they cannot read. The `agent-timeout` message no longer suggests agent arguments; the hint does, on the verbs that take them. Refusal codes are unchanged.

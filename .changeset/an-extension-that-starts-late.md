---
"@stainless-code/verdict": patch
---

When a busy computer uses up an extension's `timeout_seconds` before its program starts, verdict names the time limit.

Until now the refusal blamed the sandbox or the memory cap, with the code `extension-sandbox-unavailable`. It is `extension-limit` now, whose hint says to raise `timeout_seconds`.

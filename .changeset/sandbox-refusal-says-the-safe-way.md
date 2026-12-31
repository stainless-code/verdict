---
"@stainless-code/verdict": patch
---

When the review sandbox refuses, the `try:` line no longer offers to review without it, unless your machine, or the agent on it, has no sandbox at all. A change under review can cause such a refusal, for one with more secret files than the sandbox has room to hide, and following that line would have opened everything to it.

For that case the line now names the safe way: review the change in a fresh clone without your secret files in it, or in CI. The message says which files the change does not touch and which it names too. For the other cases the line says to fix what the message names. `--allow-unsandboxed-review` itself works as before.

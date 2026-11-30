---
"@stainless-code/verdict": patch
---

A sandboxed `verdict run --agent` or `verdict loop --agent` review that exits non-zero now says when the agent's sign-in has not been verified inside verdict's review sandbox, which may hide its login: the refusal names `--allow-unsandboxed-review` on the verbs that offer it as the way to rerun without the sandbox, along with the risk that the agent can then read your credentials. Only `claude`, `opencode`, `codex` and `pi` have signed in live inside the sandbox; every other row's login layout, a prefs-defined agent's included, comes from its CLI's documentation. The hint never appears for a verified row, an unsandboxed launch, or codex's own sandbox, and the refusal code is unchanged.

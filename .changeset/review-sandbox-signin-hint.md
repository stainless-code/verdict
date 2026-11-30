---
"@stainless-code/verdict": patch
---

A sandboxed review launch that exits non-zero now appends a hint when the agent's sign-in has not been run live inside verdict's review sandbox, which may hide its login. It appears on `verdict run --agent`, `verdict loop`, `verdict demo`, `verdict drain` and `verdict backtest` launches; `run` and `loop` also name `--allow-unsandboxed-review` as the way to rerun without the sandbox, along with the risk that the agent can then read your credentials. Only `claude`, `opencode`, `codex` and `pi` have signed in live inside the sandbox; every other row's sign-in, a prefs-defined agent's included, has not been run there. The hint never appears for a verified row, an unsandboxed launch, or codex's own sandbox, and the refusal code is unchanged.

---
"@stainless-code/verdict": minor
---

`cursor` reviews can now run wherever verdict launches a review. The composite Action has a new `allow-agent-tooling` input (default `false`), and `drain`, `demo` and `backtest replay` accept `--allow-agent-tooling`. For `agent: cursor`, set both `allow-agent-shell: true` and `allow-agent-tooling: true`: a prompt-injected diff can then make the agent run commands, and its own tooling can run code from the pull request, on your runner.

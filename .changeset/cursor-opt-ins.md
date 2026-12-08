---
"@stainless-code/verdict": minor
---

`cursor` can now be opted in wherever verdict launches a review. The composite Action has a new `allow-agent-tooling` input (default `false`), and `drain`, `demo` and `backtest replay` accept `--allow-agent-tooling`. For `agent: cursor`, set both `allow-agent-shell: true` and `allow-agent-tooling: true`: a prompt-injected diff can then make the agent run commands, and its own tooling can run code from the pull request, on your runner. On Linux `cursor` still refuses `review-sandbox-unavailable` unless the review runs unsandboxed, which the Action cannot ask for: use a macOS runner.

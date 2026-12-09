---
"@stainless-code/verdict": minor
---

The composite Action has an `allow-agent-tooling` input (default `false`) that passes `--allow-agent-tooling` to `verdict run`, beside its `allow-agent-shell` input. `cursor` needs both: `allow-agent-shell: true` and `allow-agent-tooling: true`. A prompt-injected diff can then make the agent run commands, and its own tooling can run code from the pull request, on your runner. On Linux `cursor` still refuses `review-sandbox-unavailable` unless the review runs unsandboxed, which the Action cannot ask for: use a macOS runner.

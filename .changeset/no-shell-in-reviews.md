---
"@stainless-code/verdict": patch
---

**Breaking:** a review no longer starts an agent whose model can run commands, and on Linux `codex` now reviews inside verdict's sandbox.

- Agents whose model has a shell that a review cannot turn off now refuse with `agent-has-shell`, `codex` among them: a sandbox around a shell does not count as turning it off. Pass `--allow-agent-shell` to `verdict run` or `verdict loop` to accept the agent anyway. `drain`, `demo` and `backtest replay` run only agents that need no opt-in.
- An agent you define in `settings.json` refuses the same way until it declares `"shell": "none"`.
- More agents now launch with their shell turned off. For `opencode` and `kilo`, a review runs as a `verdict-review` agent, so changes you made to their built-in agents do not apply to it.
- On Linux, `codex` reviews in verdict's sandbox, so the commands it runs can no longer read your other logins or kernel keyrings. The runner needs `bubblewrap`. To keep codex's own sandbox instead, pass `--allow-unsandboxed-review`.

The manual's Review configuration lists what each agent's model can run.

---
"@stainless-code/verdict": minor
---

**Breaking:** a review no longer starts an agent whose model can run commands, and on Linux `codex` now reviews inside verdict's sandbox.

- Agents whose model has a shell that a review cannot turn off now refuse with `agent-has-shell`, `codex` among them: a sandbox around a shell does not count as turning it off. Pass `--allow-agent-shell` to `verdict run`, `loop`, `drain`, `demo` or `backtest replay` to accept the agent anyway; `cursor` also needs `--allow-agent-tooling`, which the composite Action cannot pass yet.
- **GitHub Action and `init --ci` users:** a workflow with `agent: codex`, or another agent with a shell, now refuses. In the composite Action set `allow-agent-shell: true`; in a workflow `init --ci` generated, add `--allow-agent-shell` to the `verdict run` line. Either lets the pull request talk the model into running commands on your runner.
- An agent you define in `settings.json` refuses the same way until it declares `"shell": "none"`.
- More agents now launch with their shell turned off. For `opencode` and `kilo`, a review runs as an agent of its own, named `verdict-review-…`, so changes you made to their built-in agents do not apply to it.
- `kilo` refuses `agent-runs-code` while `KILO_CONFIG_CONTENT` is set: Kilo skips that whole value when any part of it is invalid, the shell denial included. Unset it for the review.
- On Linux, `codex` reviews in verdict's sandbox, so the commands it runs can no longer read the login and credential files verdict hides (the manual lists them) or kernel keyrings; a secret kept anywhere else stays readable. The runner needs `bubblewrap`. To keep codex's own sandbox instead, pass both `--allow-agent-shell` and `--allow-unsandboxed-review`, with no argument after `--` that sets its sandbox or approvals.

The manual's Review configuration lists what each agent's model can run.

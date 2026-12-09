---
"@stainless-code/verdict": minor
---

**Breaking:** a review no longer starts an agent whose model can run commands, and on Linux `codex` now reviews inside verdict's sandbox.

- Agents whose model has a shell that a review cannot turn off now refuse with `agent-has-shell`, `codex` among them: a sandbox around a shell does not count as turning it off. Pass `--allow-agent-shell` to `verdict run`, `loop`, `drain`, `demo` or `backtest replay` to accept the agent anyway; `cursor` also needs `--allow-agent-tooling`. `--allow-shell` on `run` implies `--allow-agent-shell`, and also gives the agent its own tools back.
- **GitHub Action and `init --ci` users:** a workflow with `agent: codex`, or another agent with a shell, now refuses. In the composite Action set `allow-agent-shell: true`; in a workflow `init --ci` generated, add `--allow-agent-shell` to the `verdict run` line. Either lets the pull request talk the model into running commands on your runner.
- An agent you define in `settings.json` refuses the same way until it declares `"shell": "none"`.
- Eleven more agents now launch with their shell turned off, joining `bob`, `claude` and `pi`: `codebuddy`, `continue`, `copilot`, `droid`, `grok`, `kilo`, `kode`, `neovate`, `opencode`, `qwen` and `vibe`. For `opencode` and `kilo`, a review runs as an agent of its own, named `verdict-review-…`, so changes you made to their built-in agents do not apply to it.
- `kilo` refuses `agent-runs-code` while `KILO_CONFIG_CONTENT` is set: Kilo skips that whole value when any part of it is invalid, the shell denial included. Unset it for the review.
- On Linux, `codex` reviews in verdict's sandbox, with its own sandbox turned off inside it, so the commands it runs can no longer read the login and credential files verdict hides (the manual lists them) or kernel keyrings, and the network, unix-socket and loopback rules of every other agent apply to it; a secret kept anywhere else stays readable. The runner needs `bubblewrap`: without it `codex` refuses `review-sandbox-unavailable`.
- To keep codex's own sandbox on Linux instead, pass both `--allow-agent-shell` and `--allow-unsandboxed-review` (on `run` and `loop`). codex then runs outside verdict's sandbox, in your network, and `run` warns that its commands can read your credential files and kernel keyrings. If you pass an argument after `--` that sets codex's sandbox or approvals, the opt-out runs it with no sandbox of verdict's choosing.

The manual's Review configuration lists what each agent's model can run.

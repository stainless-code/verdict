---
"@stainless-code/verdict": minor
---

A review no longer starts language servers or other tooling that runs code from the reviewed tree. Without `--allow-shell`, a review launch and its identity probe now turn off the language servers, formatters and the like that an agent starts by itself, where the agent has a switch for that alone (`claude`, `kilo`, `opencode`, `qwen`); your plugins, commands and sign-ins stay. An agent with no such switch, or one nobody can check, refuses `agent-runs-code` before anything starts. The manual's "Review configuration" lists every agent with its source.

**Breaking:**

- These agents now refuse a review unless you pass the new `--allow-agent-tooling` flag to `verdict run` or `verdict loop` (`--allow-shell` implies it): `adal`, `agy`, `amp`, `auggie`, `autohand`, `bob`, `codearts`, `codebuddy`, `commandcode`, `copilot`, `cortex`, `crush`, `cursor`, `devin`, `droid`, `fx`, `grok`, `hermes`, `junie`, `kimchi`, `openclaw`, `pa`, `qoder`, `qodercn` and `rovodev`.
- Every agent you define under `agents` in `settings.json` now refuses the same way.
- `drain`, `demo` and `backtest replay` take no opt-in, so they no longer run any of the agents above, and `demo` no longer picks one by itself. Switch to an agent that needs none.
- A workflow from `verdict init --ci` for one of those agents refuses as it stands; a newly generated one says so in a comment.
- `claude`'s review write grant covers only the `.json` files of the bundle directory, and its denial includes the `LSP` tool.
- `opencode` and `kilo` reviews set `formatter` and `lsp` to `false` in `OPENCODE_CONFIG_CONTENT` and `KILO_CONFIG_CONTENT`, keeping your other keys. A value that is not a plain JSON object now refuses `agent-runs-code`.

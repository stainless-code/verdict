---
"@stainless-code/verdict": patch
---

A review launch leaves the model no tool to search or fetch the web with. A malicious diff could use one to carry text of your repository out, and `opencode` failed the whole phase with `Cancelled a request for input this run cannot answer: Web Search`. `opencode` and `kilo` now run a review with an agent that may read, search, edit and load a skill, and nothing else; your MCP servers are not available to it. `claude`, `codex`, `continue`, `grok`, `neovate` and `qwen` lose their web tools during a review. `--allow-shell` gives an agent its own tools back.

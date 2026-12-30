---
"@stainless-code/verdict": patch
---

A review agent can write only its answer. Of its copy of the repository it can write the folder its answer goes to and a private `TMPDIR`; the rest is read-only, in the review sandbox and without it. `--allow-shell` leaves the copy writable.

A review launch leaves the model no tool to search or fetch the web with. A malicious diff could use one to carry text of your repository out, and `opencode` failed the whole phase with `Cancelled a request for input this run cannot answer: Web Search`. `opencode` and `kilo` now run a review with an agent that may read, search, load a skill, and write its answer, and nothing else; your MCP servers are not available to it. `claude`, `codex`, `continue`, `grok`, `neovate` and `qwen` lose their web tools during a review, and `grok` gets a list of file tools. `--allow-shell` gives an agent its own tools back.

Three agents ask for more than before. `continue` starts your MCP servers and gives the model their tools, so a review with it needs `--allow-agent-tooling`. `neovate` needs version 0.19 or later. With `neovate`, `qwen`, and `grok`, a review no longer offers the tools of your MCP servers. `kilo` refuses a review when it does not know the review's agent.

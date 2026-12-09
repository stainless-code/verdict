---
"@stainless-code/verdict": minor
---

`verdict acp` now opens chat sessions, so ACP chat clients such as Neovim's agentic.nvim, the Zed agent panel, and JetBrains AI Assistant can read your review findings with the `/bundles`, `/findings`, `/finding`, and `/copy` slash commands. `initialize` now publishes its capabilities under the ACP key `agentCapabilities`, and the old `capabilities` key is gone. _Migrate:_ clients that read `initialize`'s `result.capabilities` must read `result.agentCapabilities`.

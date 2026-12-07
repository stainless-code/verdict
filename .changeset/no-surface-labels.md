---
"@stainless-code/verdict": patch
---

`mcp`, `acp`, `lsp`, `serve`, the Go SDK, and the TypeScript client no longer carry an "experimental" label of their own in the usage text, `lsp --help`, the manual, or the docs. The whole product is pre-1.0, and the manual now says so once, under "Stability before 1.0".

**Breaking:** the MCP `initialize` result no longer sends `serverInfo.experimental`. The manual's MCP, ACP, and LSP headings, and their links, changed with the wording. No surface is called stable or frozen either: the `--json` envelope is the versioned contract.

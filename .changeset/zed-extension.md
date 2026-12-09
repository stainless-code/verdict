---
"@stainless-code/verdict": minor
---

verdict has a Zed extension: with `verdict` installed, Zed shows its review findings as diagnostics, hovers and quick fixes in the common languages it lists, once you trust the worktree. It runs the binary from `lsp.verdict.binary.path` or your `PATH` and never downloads one. It is not in Zed's extension registry yet: until it is, install it as a dev extension. Run `zed: install dev extension` and select `clients/zed`; Zed compiles it, so Rust must come from rustup.

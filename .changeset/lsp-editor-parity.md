---
"@stainless-code/verdict": minor
---

`verdict lsp` now does more than publish diagnostics, in any LSP client:

- **Hover** on a finding shows its severity, rung, status, body, evidence quote, lens, rule, KB-IDs linked to their rows, and proof status, `stale` included.
- **Code actions** accept a finding (mark it `addressed`), dismiss it as a false positive with a reason, or verify it under `verify --sandbox`'s rules.
- **Commands** `verdict.accept`, `verdict.dismiss` and `verdict.verify` do the same for a client that binds keys.

**Breaking:** `verdict lsp` can now write local state. Start it with `--read-only` to keep the read-only behavior: no code action is offered and every write command refuses `read-only-tool`.

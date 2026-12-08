---
"@stainless-code/verdict": patch
---

From your editor you can now apply the patch a `verdict fix` pass wrote, turn an accepted finding into a knowledge-base rule, and author lens packs.

- **Fix patches.** The VS Code extension shows `fix.patch` in the diff view, then applies or discards it. Other editors that take versioned workspace edits get a quick fix. A file that changed since the patch was made is refused, never fuzzy-matched.
- **Promote.** "Promote to Knowledge Base…" asks for the rule in your own words and records it with the finding as its provenance.
- **Packs.** An open `pack.json` is checked against the published schema, and "Test Lens Pack" shows failing eval cases on the files they are about.

`verdict lsp` gains `verdict.patch`, `verdict.applyPatch`, `verdict.promote` and `verdict.packTest`; `pack test --json` names the file behind each failed or skipped case. Under `--read-only` and in Restricted Mode, nothing applies or promotes.

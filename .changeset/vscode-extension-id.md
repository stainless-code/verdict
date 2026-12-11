---
"@stainless-code/verdict": patch
---

The VS Code extension's ID is now `stainless-code.verdict-vscode` on both the VS Code Marketplace and Open VSX. The Marketplace refused the 0.9.0 extension because another publisher already holds the name `verdict`, and Marketplace names are unique across publishers. If you installed `stainless-code.verdict` 0.9.0, from Open VSX or the release's `.vsix`, uninstall it before you install `stainless-code.verdict-vscode`: both register the same commands, so the second to activate fails. The old ID gets no further updates.

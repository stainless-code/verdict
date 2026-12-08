---
"@stainless-code/verdict": minor
---

verdict has a VS Code extension: run a review of staged changes, a branch, or a pull request with the cost estimate first, browse findings and review threads, accept, dismiss, or verify from the editor, watch merge readiness and spend in the status bar, and open the dashboard in a tab. It ships as a `.vsix` attached to each release, and is published to whichever of the VS Code Marketplace and Open VSX the project has configured.

For editors, `verdict lsp` gains `verdict.bundles`, `verdict.findings`, and `verdict.threads` commands, `verdict serve` gains `--embed-vscode` (loopback only) so a VS Code webview can show the dashboard, and `fetch --preview` and `fetch-local --preview` report `data.preview.estimate`. On Windows, the TypeScript client now ends verdict's whole process tree, agent included, when it cancels or times out a call.

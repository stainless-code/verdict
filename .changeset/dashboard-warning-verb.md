---
"@stainless-code/verdict": patch
---

Warnings from the shared query layer now name the command actually running: `verdict dashboard` reports `dashboard:` warnings instead of `serve:`, and the MCP, ACP, and LSP surfaces name themselves too. `verdict serve` still reports `serve:`.

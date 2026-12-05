---
"@stainless-code/verdict": patch
---

Warnings and refusals from the shared query layer now name the command actually running: `verdict dashboard` reports `dashboard:` warnings instead of `serve:`, the MCP, ACP, and LSP surfaces name themselves too, and a `report --html` startup refusal names `report` (its exported snapshot still carries serve's envelopes). `verdict serve` keeps its warning and refusal spellings; an old discovery registry rebuilds once on upgrade, so `discovery.cached` and `scanned_at` change on that first run. The discovery registry is now schema 2 and shared as one entry per root: stored scan warnings carry no command name, so a warm cache hit renders under whichever command asked.

---
"@stainless-code/verdict": patch
---

Refusal messages and warnings from the shared query layer now name the command actually running: `verdict dashboard` reports `dashboard:` warnings instead of `serve:`, the MCP, ACP, and LSP surfaces name themselves too, and a `report --html` startup refusal names `report` while its exported snapshot keeps serve's envelopes. `verdict serve` keeps its warning and refusal spellings. Serve and dashboard now share one cached scan per root instead of one per command, so a warm cache hit renders its warnings under the command that asked; the cache format changed, so upgrading rebuilds it once and `discovery.cached` and `scanned_at` change on that first run.

---
"@stainless-code/verdict": patch
---

`query-cost` and `verdict://cost` now read the same `budget.json` receipt join as `report --cost`. A two-finder bundle whose spend only settled receipts recorded is now priced by every cost surface, instead of reporting `missing-cost` and `partial`. When settled receipts priced a bundle, the totals and the repo and week rows carry `measured_usd` and `measured_receipts`; a `by: model` grouping carries them on the totals only. A bundle with a `cost.json` and no settled receipts omits both fields.

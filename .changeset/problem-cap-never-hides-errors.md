---
"@stainless-code/verdict": patch
---

A review can no longer be approved by `record` or `post`, or accepted by `run`, by drowning an error in warnings: past 50 problems, every error still counts and still decides the outcome. The 50-problem cap now only limits what is listed — errors keep their place in the list, and the evidence receipt's new `gaps_omitted` says how many gaps it leaves out.

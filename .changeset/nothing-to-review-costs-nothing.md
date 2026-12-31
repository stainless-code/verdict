---
"@stainless-code/verdict": patch
---

`verdict run` no longer starts an agent for an empty local change. After `fetch-local --staged` with nothing staged, or on a clean tree, it paid for up to four launches and then failed. It now stops first with the new code `nothing-to-review` and says how to fetch a change that has something in it. When every changed file is excluded, it names them with their rule instead of calling the change empty. `--print`, `loop` and pull requests work as before.

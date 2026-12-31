---
"@stainless-code/verdict": patch
---

A review no longer stops now and then with `could not make its review snapshot` and `no such file or directory` when two agents work at once.

`run` copies the bundle for each agent. If it replaced a file in the bundle for one agent at that moment, such as `budget.json`, the copy for the other could stumble over the temporary file, which was already gone. This has been so since 0.8.0. Now the copy leaves these temporary files out. If any other file of the bundle goes missing meanwhile, the run still refuses.

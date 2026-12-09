---
"@stainless-code/verdict": patch
---

On macOS, an evidence extension no longer fails with "the program left processes running behind it" or "exited 137" because another extension was starting at the same moment. The sweep that ends what a run left behind could take a process of another run, caught while its sandbox was being applied, for its own, report it as left behind, and kill it.

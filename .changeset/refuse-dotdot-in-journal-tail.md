---
"@stainless-code/verdict": patch
---

The review journal's path check now refuses a `..` anywhere in the directories verdict creates for itself, not only below a `.verdict` directory. verdict builds no such path, so nothing that worked before is refused.

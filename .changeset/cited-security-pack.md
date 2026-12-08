---
"@stainless-code/verdict": patch
---

The built-in `verdict/security` pack (1.2.0) now cites a primary source for each factual claim, and its rules are corrected where a source did not support them: argument-list process calls, ORM queries, JWT library behaviour, redirect following, Go's `math/rand`, unsafe PyYAML loaders, and several "do not flag" exemptions. Expect different findings from the security lens on code those rules cover. The sources and their licences ship in the pack's `examples/` folder.

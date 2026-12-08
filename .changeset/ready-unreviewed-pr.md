---
"@stainless-code/verdict": patch
---

`verdict ready` run on a freshly fetched PR, before any review is recorded, no longer blocks on `compliance-unknown` and advises nudging the author. A PR held back only by work on the review side now recommends `review` instead of `nudge-author`. That work is pending required checks, required profile work, missing cross checks, an unreadable findings store, or an exclusion that withholds required review. A findings store that exists but cannot be read still blocks, and the blocker now names what is wrong with it. A `findings.json` that is a directory, a dangling link, or unreadable now refuses `corrupt-store` rather than `missing-findings`.

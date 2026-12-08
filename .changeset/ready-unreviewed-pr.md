---
"@stainless-code/verdict": patch
---

`verdict ready` run on a freshly fetched PR, before any review is recorded, no longer blocks on `compliance-unknown` and advises nudging the author. A PR held back only by pending required checks or required profile work now recommends `review` instead of `nudge-author`. A findings store that exists but cannot be read still blocks, and the blocker now names what is wrong with it. A `findings.json` that is a directory, a dangling link, or unreadable now refuses `corrupt-store` rather than `missing-findings`.

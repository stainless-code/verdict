---
"@stainless-code/verdict": patch
---

`verdict ready` run on a freshly fetched PR, before any review is recorded, no longer blocks on `compliance-unknown` and advises nudging the author. A PR held back only by work on the review side now recommends `review` instead of `nudge-author`. That work is pending required checks, required profile work, missing cross checks, a capture to re-fetch, or an exclusion that withholds required review. A findings store that exists but cannot be read still blocks, as `store-unreadable`, and the blocker names what is wrong with it. The commands that read `findings.json` (`report`, `verify`, `handoff`, `calibrate` and `threads resolve`, among others) now refuse `corrupt-store`, rather than `missing-findings`, when it is a directory, a dangling link, or unreadable; `ready` reports that store as the `store-unreadable` blocker instead of refusing.

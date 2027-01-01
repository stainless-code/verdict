---
"@stainless-code/verdict": patch
---

`verdict run` starts each agent sooner in big repositories.

Every agent works in a copy of its own. On Linux and macOS `run` now makes it several folders at once, and on macOS it clones the whole folder where the disk can (APFS). A clone is read once before the agent starts and compared with what verdict wrote, as every copy is. What the agents see stays the same.

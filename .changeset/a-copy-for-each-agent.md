---
"@stainless-code/verdict": patch
---

`verdict run` starts each agent sooner in big repositories.

Every agent works in a copy of its own. On Linux and macOS `run` now makes it several folders at once, and on macOS it clones the whole folder where the disk can (APFS). A clone is read once before the agent starts and compared with what verdict wrote, as every copy is. What the agents see stays the same.

A whole `run` with one agent on the TypeScript repository (70,000 files), on GitHub's machines, with the one copy less that this release also brings:

|         | before | now   |
| ------- | ------ | ----- |
| Linux   | 12.2 s | 8.4 s |
| macOS   | 83 s   | 57 s  |
| Windows | 168 s  | 98 s  |

In a repository of 1,000 files it is the same as before on Linux and macOS, and 1.4 s instead of 2.3 s on Windows.

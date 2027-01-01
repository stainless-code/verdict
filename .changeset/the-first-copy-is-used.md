---
"@stainless-code/verdict": patch
---

`verdict run` makes and deletes one copy of the repository less on Linux and Windows.

Until now it made a first copy that no agent used, and from it one for each agent. Now the first agent gets the first copy, and the later ones are written from one file that holds its content. Each copy is still compared with what verdict wrote, file by file, before its agent starts.

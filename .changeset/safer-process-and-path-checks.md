---
"@stainless-code/verdict": patch
---

Ending or canceling a command can no longer signal an unrelated process that was given a finished process's number.

A launch or probe that verdict does not sandbox now also refuses when a directory above it has an access list that lets another user write, and not only when its owner or mode does.

On Linux, `verify --sandbox` now refuses to start when a login you keep as a symlink is replaced while the sandbox is being built.

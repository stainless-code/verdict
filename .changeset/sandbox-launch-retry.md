---
"@stainless-code/verdict": patch
---

On Linux, `verify --sandbox` and extension runs no longer report a sandbox that failed to build as the command's own failure. When bubblewrap ends before the command starts — most often because a file in your home or `~/.cache` was deleted at the moment it was mounted, so it exits 1 with `Can't bind mount ... No such file or directory` — verdict now builds the sandbox again, up to three launches in all, and checks each one before the command runs. A command that started and failed is never run again.

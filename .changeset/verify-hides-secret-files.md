---
"@stainless-code/verdict": patch
---

`verdict verify --sandbox` hides the secret files of your checkout from the command it runs.

The command runs in a copy of the checkout that leaves out what git ignores, but a test that names a full path could read `.env`, `*.pem` and the like in the checkout and in its other worktrees, and the raw diffs in `.verdict/state`. They are hidden now, on Linux and macOS, by the same rule as for a review agent. The command never had network access, but what it printed was stored in the review folder: if you ran `verify --sandbox` on code you do not trust, look at the recorded output.

What stays readable in the copy: a secret file that git tracks, such as a committed `server.pem`, and what `verify.share` lends to the command.

Secret files of other projects on your machine stay readable by their full path. The help, the manual and the output of `verify --sandbox` say so. The manual also names three ways to a secret of the checkout itself that stay open: a hard link under another name, on macOS the file that a linked `.env` leads to, and what Git holds, such as a stash.

What to change: a test that read your `.env` by its full path no longer finds it. Pass the value with `--env-allowlist`. If the checkout is too large to look through in 20 seconds, or the sandbox has no room for all files that git ignores, `verify --sandbox` refuses `sandbox-unavailable`.

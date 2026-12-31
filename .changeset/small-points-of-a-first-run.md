---
"@stainless-code/verdict": patch
---

A review keeps its "unfinished" mark whatever interrupts verdict, and several messages name the way on.

- A `fetch` that is killed while it moves a review can no longer bring back an unfinished one without its mark. If a review that was written during a fetch cannot be moved, the bundle stays refused until the next fetch.
- `record`, `post` and `report --compare` do not count a draft either when its reviewer ends while the file is being read.
- `run` and `verify --sandbox` refuse where git cannot list the worktrees of the repository. They hid only the secret files of the checkout at hand and said nothing.
- `verdict loop` keeps its receipts out of git: `.verdict/loop/` has an ignore file of its own, so `git add .verdict` no longer takes them. Receipts that are already committed stay: remove them with `git rm --cached -r .verdict/loop`.
- `run --print` without `--finders 1` shows the command that works. A missing `patch.json` or `review.json` says what to write, or what writes it, and after two silent reviewers the hint says how to get at the command.
- `verdict uninstall` of a program file that you copied by hand says to delete the file. It named the command that installs verdict.
- The MCP server closes the files that `verify --sandbox` holds open.

---
"@stainless-code/verdict": patch
---

`verdict init` no longer calls the files it just wrote a dirty worktree. It lists them as not committed yet and says why they need a commit; only other changes are still reported as dirty. After `init --ci`, the `next:` line also names the step that installs the agent and the secret with its key, and on GitLab `glab` and `GITLAB_TOKEN`, so the first run in CI does not fail for the lack of them.

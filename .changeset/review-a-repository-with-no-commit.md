---
"@stainless-code/verdict": patch
---

`fetch-local` now reviews the working tree of a repository that has no commit yet. It diffs against the empty tree of the repository's object format (SHA-1 or SHA-256), as `--staged` already did, instead of failing at `git diff HEAD`. Files staged, marked with `git add -N`, or edited since staging are in the bundle; untracked files stay out and are warned about, as in any repository. `record` and `report` check such a bundle's freshness the same way.

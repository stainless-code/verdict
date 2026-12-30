---
"@stainless-code/verdict": minor
---

`verdict run` finishes a review of uncommitted work with two finders. It ended with `execution manifest binding mismatch: head_sha` after every agent had run, for an edited working tree and for `fetch-local --scan`, and `record` then refused `verification/verdicts.json needs head_sha`.

A review of uncommitted work now counts for exactly the content it read. `run`, `record`, and `gate` compare HEAD, the index, and the working tree with it, path by path, and refuse `coverage-stale` when one holds a version that was not reviewed. Staging or committing what was reviewed keeps the review, by whole files, and the gate names the reviewed files that HEAD does not hold. This also covers `--staged`, the files of a `--scan`, and a review of some paths alone. The gate also refuses content that was staged unread before the review. `run` checks before it launches an agent and warns when files change while the agents run. The diff and the check read the same index, so nothing counts as read that the diff does not show: a submodule's new commit, one that became a file, or a line that a git filter adds.

No setting of git hides part of a change any more: with `diff.relative=true`, a fetch from a subfolder left out everything outside it. No `GIT_*` variable does either: with `GIT_LITERAL_PATHSPECS=1` the diff was empty and the gate said yes. In a sparse checkout, a file outside of it that is on disk is read too. A fetch now stops when its diff lacks a changed file, and an empty diff over a changed checkout is no yes. The diff of a file behind a filter such as git-lfs or git-crypt shows its text from disk instead of an id and a size. Where no text can be shown, as for a binary file, the gate's yes names the file.

A review of commits that ended at HEAD (`--base`, `--range`) is a yes only while HEAD holds that content. It passed after any later commit. For a range with another end, or a `--stash`, the gate says which commits its yes is about (`data.note` in `--json`). `gate --require-head` on a local review asks that HEAD holds what was reviewed, and no longer sends to `post`.

A renamed file is withheld by its old and its new name, whatever the folder is called.

The bundle gains `reviewed-state.json`, and the coverage receipt names the state in a new field, `reviewed`. Fetch a local review again that an older version fetched.

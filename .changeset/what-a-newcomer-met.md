---
"@stainless-code/verdict": minor
---

**Breaking:** `verdict show` prints a finding as text instead of JSON.

A script that reads its output needs `verdict show … --json`, which is unchanged and has every field: there the finding is `data.item`.

Verdict also says more clearly what is wrong:

- `run` with two reviewers names the errors in an answer that stayed invalid, for example `$.findings[0].severity: unknown severity "blocker"`. Before, it only counted them.
- `demo` prints the review without HTML, comments and diagrams, and leaves out counts of zero. `--json` has the whole text as before.
- `doctor` without a login says so, instead of calling the missing token fine-grained.
- A command without a target, in a repository without a remote, names the newest local review to use.

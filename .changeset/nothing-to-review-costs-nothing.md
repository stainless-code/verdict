---
"@stainless-code/verdict": patch
---

`verdict run` starts no agent for a change with nothing in it to review: an empty diff, or one whose files are all excluded, such as a lockfile alone. It paid for up to four launches before. It now writes the review itself and exits 0, so `record`, `gate` and `post` go on and a job that was green stays green. The warning, the review and the text that `post` publishes say that nothing was reviewed, and name the excluded files with their rule. A change with a spec, context or a finding that is still open gets its agent as before, and so does `loop`.

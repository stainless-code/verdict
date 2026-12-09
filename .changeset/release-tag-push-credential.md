---
"@stainless-code/verdict": patch
---

The release job's checkout no longer keeps a git credential on disk. The release tag is pushed to the repository's own GitHub URL with a credential that is handed only to `github.com`, with git hooks off, and the push is refused if any git config would rewrite that URL.

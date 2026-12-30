---
"@stainless-code/verdict": patch
---

The first steps say what helps. In a repository without a commit, `verdict demo` and `verdict fetch-local` tell you to make a first one instead of sending you to `gh auth status` or `fetch-depth`. `demo` no longer warns that it could not name the reviewed content, and its last command ends with `verdict gate`. The macOS warning about secrets in your environment links the manual on the web instead of naming a file you do not have.

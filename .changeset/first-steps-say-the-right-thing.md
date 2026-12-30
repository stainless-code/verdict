---
"@stainless-code/verdict": patch
---

The first steps say what helps. In a repository without a commit, `verdict demo` and `verdict fetch-local` tell you to make a first one instead of sending you to `gh auth status` or `fetch-depth`. `demo` no longer warns that it could not name the reviewed content, and its last command ends with `verdict gate`. The macOS warning about secrets in your environment links a page that opens instead of naming a file you do not have.

`verdict fetch-local` names the untracked files of the whole repository, also when you run it in a subfolder. A `gate` that passes says in its verdict line which untracked files were not reviewed: `gate: PASS, but 2 untracked files were not reviewed: a.txt, b.txt`. The exit code stays 0. Verdict's own `.verdict/` files are never counted.

`verify --sandbox-network-only` no longer warns that the command can read the environments of your other programs: Linux keeps those from it. It names what the command can read, your files and the command lines of your programs.

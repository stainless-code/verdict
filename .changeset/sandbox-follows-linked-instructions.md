---
"@stainless-code/verdict": patch
---

On Linux, `verdict demo` and every review with `claude` run when `~/.claude/CLAUDE.md`, or another of its settings files, is a link into your dotfiles. Before, the sandbox refused to start. The review reads the file through the link and can change neither the link nor the file. A link that leads through a directory the review may write is still refused, and the message says why.

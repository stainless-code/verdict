---
"@stainless-code/verdict": minor
---

Review and `verify --sandbox` launches now also hide copies kept beside a credential: every file, directory or link next to a credential path whose name starts with its name, such as `~/.netrc.backup` or `~/.ssh.old`, with what such a link leads to. A reviewing agent still reads the copies of its own login.

**Breaking:** the rule is on the name, so it also hides unrelated entries such as `~/.aws-sam`, `~/.config/ghostty`, or `~/.envrc`. A command under `verify --sandbox` can no longer read them, and a checkout inside such a directory refuses: move it, or rename the directory.

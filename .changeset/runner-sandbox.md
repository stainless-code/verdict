---
"@stainless-code/verdict": patch
---

The workflow files that `verdict init --ci` writes for GitHub, Forgejo and GitLab prepare the review sandbox on a Linux runner: they install bubblewrap and, on Ubuntu 24.04, load Ubuntu's AppArmor profile that lets bubblewrap alone make user namespaces. The GitHub Action does the same. Without it every review on a runner that lacks bubblewrap refused `review-sandbox-unavailable`, `claude` included, and only the file for `codex` said so.

A file you generated before does not have the step, and `verdict upgrade` does not touch it. Print a new one with the flags you made yours with, `verdict init --ci <host> --agent <name> --print`, and copy the step "Prepare the review sandbox (Linux runners)" into your file. `--yes` would write the whole file and `.verdict/config.json` new.

A file for an agent that Linux refuses anyway names the agents that work there. `verdict doctor` has new warnings, each with the command that helps on Linux, macOS or Windows: `agent-cli`, `review-sandbox`, and `ci-workflow` for a generated file without the step.

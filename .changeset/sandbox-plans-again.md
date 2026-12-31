---
"@stainless-code/verdict": patch
---

On Linux, a review no longer fails as `agent-failed` because another program created or deleted a folder in your home or `~/.cache` while verdict built the sandbox (`bwrap: Can't bind mount … (deleted)" in mount table`). Verdict now plans the sandbox again and retries, three tries in all, for reviews, `verify --sandbox` and extensions. It retries only while the agent or command has not started, so no model call is made or paid for twice. If the folder keeps changing, the refusal is `review-sandbox-unavailable` (`sandbox-unavailable` from `verify`) and names it.

---
"@stainless-code/verdict": patch
---

A Git command that hangs while verdict snapshots your repository for a review is now stopped at the run's `--timeout`, and the refusal says the agent never started and points at the hung Git read instead of the agent. `--timeout` now covers this snapshot step as well as the agent.

---
"@stainless-code/verdict": patch
---

`verdict run` no longer reports a finished review as a timeout. An agent that exited in time but left a process running, as codex does with a `git fetch` of its plugin list, ended with `ran past the 300s watchdog` and exit 1. `run` ends what the agent left behind, warns, and judges the agent by its exit code and its review. If something cannot be ended, the run fails and says so.

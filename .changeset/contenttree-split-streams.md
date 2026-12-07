---
"@stainless-code/verdict": patch
---

A warning or trace line git prints while `verify` or `run` snapshots your checkout no longer mixes into the output verdict reads, which could refuse the snapshot, and a failed git call now names git's `fatal:` line. Cleaned file contents stream into the snapshot instead of being held in memory.

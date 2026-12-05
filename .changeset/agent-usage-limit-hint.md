---
"@stainless-code/verdict": patch
---

When a review agent stops because it hit its provider's usage limit, `run` and `loop` now say so and suggest waiting for the limit to reset or rerunning with another agent (`--agent <name>`), instead of telling you to fix the invocation. Agents you define in settings get the same hint when they run one of the supported CLIs.

---
"@stainless-code/verdict": patch
---

When a review agent exits non-zero (`agent-failed`) or writes no review (`no-review-artifact`), the `try:` hint now names both likely causes and the remedy for each: fix the invocation, or, if the agent declined the content, re-run with another agent (`--agent <name>`). The refusal codes are unchanged.

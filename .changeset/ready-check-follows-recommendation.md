---
"@stainless-code/verdict": patch
---

`ready --check` now exits 0 whenever the recommendation is `review`, so a repository that requires `head-current` or `no-live-threads` reaches the agent review instead of failing the readiness pre-check that guards it.

Behaviour change to check before upgrading:

- `ready --check` exits 1 only when the recommendation is `wait` or `nudge-author`: a draft, failing or unknown CI, a conflict, a closed pull request, or anything else the author owns. A blocker only the review can clear (`compliance-pending`, `profile-work`, `review-insufficient`, `compliance-unknown`, `compliance-conflict`) now exits 0. The `ready` field and the blocker list in `--json` are unchanged, so a caller that needs every blocker clear should read `data.ready` rather than the exit code.

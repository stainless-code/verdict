---
"@stainless-code/verdict": minor
---

`ready --check` now exits 0 whenever the recommendation is `review`, so a repository that requires `head-current` or `no-live-threads` reaches the agent review instead of failing the readiness pre-check that guards it.

Behaviour change to check before upgrading:

- `ready --check` exits 1 only when the recommendation is `wait` or `nudge-author`: a draft, failing or unknown CI, an unreadable findings store, a conflict, a closed pull request, or anything else the author owns. Under `--filter`, a trigger that does not match also exits 1, refusing `filtered-out`. A blocker only the review can clear (`compliance-pending`, `profile-work`, `review-insufficient`, `compliance-unknown`, `compliance-conflict`) now exits 0. The `ready` field and the blocker list in `--json` do not depend on `--check`, so a caller that needs every blocker clear should read `data.ready` rather than the exit code.
- A findings store that exists but cannot be read now blocks as `store-unreadable` instead of `compliance-unknown`, recommends `wait`, and fails `ready --check`. `record` and `post` refuse that store, so a review could never clear it: restore or remove the file. `compliance-unknown` now means only that the captured provenance does not verify, which the next fetch redoes, so it still exits 0.
- A check that is still running does not fail `ready --check`; add `--wait-for build --timeout <duration>` to wait for it.

**Breaking:** the MCP `ready` tool no longer accepts `check`, and a client that sends it is refused as an unknown argument. It never gated, so `check: true` only looked like a gate: MCP tools are advisory reads, like `report`. _Migrate:_ stop sending `check` and read `ready` and `recommendation` in the answer. The CLI and the Go SDK keep `--check`.

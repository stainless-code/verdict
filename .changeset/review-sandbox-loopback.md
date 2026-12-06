---
"@stainless-code/verdict": patch
---

A sandboxed review agent on macOS can no longer reach a service listening on the machine's own loopback: the review profile denies every connection to `127.0.0.0/8` and `::1`, so a prompt-injected diff cannot drive a local Docker API, a dev server, a database console, or a debugger port. Remote egress — the agent's model API — is unchanged. A model server bound to loopback is now out of reach for a review launch: point the agent at a remote endpoint, or review with `--allow-unsandboxed-review`. On Linux loopback stays reachable until the review sandbox gets its own network namespace (STA-539), which `SECURITY.md` now states.

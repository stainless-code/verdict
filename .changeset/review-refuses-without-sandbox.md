---
"@stainless-code/verdict": patch
---

**Breaking:** a review on a host that cannot sandbox it, Linux without `bubblewrap` or a macOS Seatbelt probe that fails, now refuses `review-sandbox-unavailable` for every agent. `claude` ran there unsandboxed with a warning before, which left your credential files and your network open to a prompt-injected diff. `codex` off Linux keeps its own sandbox and still runs. A preview with `--print` reports the `unavailable` posture and refuses nothing.

Migration: install `bubblewrap` and let it create user and network namespaces, or pass `--allow-unsandboxed-review` to `run` or `loop` for a pull request you trust. The opt-out is the one way to review without the sandbox. Your own Claude settings no longer decide whether `claude` may run without it.

---
"@stainless-code/verdict": minor
---

**Breaking:** a review on a host that cannot sandbox it, Linux without `bubblewrap` or a macOS Seatbelt probe that fails, now refuses `review-sandbox-unavailable` for every agent. `claude` ran there unsandboxed with a warning before, which left your credential files and your network open to a prompt-injected diff. `codex` off Linux keeps its own sandbox and still runs. A preview with `--print` refuses nothing and probes nothing: it reports `unavailable` for a host with no mechanism to probe (no `bubblewrap`, Windows), but cannot see a probe that would fail, such as a macOS Seatbelt failure, so it can still report `sandboxed` where a real launch refuses.

Migration: install `bubblewrap` and let it create user and network namespaces, or pass `--allow-unsandboxed-review` to `run` or `loop` for a pull request you trust. The opt-out is the one way to review without the sandbox. Your own Claude settings no longer decide whether `claude` may run without it.

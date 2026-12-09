---
"@stainless-code/verdict": patch
---

On Linux, a sandboxed review agent and a `verify --sandbox` command can no longer connect to your machine's unix sockets or use its kernel keyrings. A daemon's socket outside the hidden directories used to answer them, and a login stored in a keyring could be read. Both now run under a system call filter, and a host that cannot load it refuses the launch instead of running without it. Writes into the credential directories `verify --sandbox` hides now fail too, and a credential store inside another one no longer stops the sandbox from starting. `verify --rerun` never opens unix sockets that the recorded run had shut: records that do not say count as shut.

**Breaking on Linux:**

- A command or agent tool can no longer connect to a host unix socket, or serve one of its own: it gets `operation not permitted`, so a test suite that serves one fails under `verify --sandbox`. Stream and seqpacket `socketpair` still work. For content you trust, `{"sandbox": {"verify_unix_sockets": true}}` or `{"sandbox": {"review_unix_sockets": true}}` in your settings opens the sockets, and every run that uses it warns.
- A user or group that only a directory daemon knows may no longer resolve to a name inside the sandbox.
- 32-bit programs and `io_uring` are unavailable inside it.
- `--sandbox` and sandboxed reviews need `seccomp` filtering, and amd64 or arm64.

`codex` reviews in this sandbox too, so the filter applies to the commands it runs. Only `--allow-agent-shell --allow-unsandboxed-review`, which keeps codex's own sandbox outside verdict's, loads no filter: its commands can then read your kernel keyrings. If your arguments after `--` also set codex's sandbox or approvals, it runs with no sandbox of verdict's choosing.

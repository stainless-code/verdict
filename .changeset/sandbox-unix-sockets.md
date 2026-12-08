---
"@stainless-code/verdict": patch
---

On Linux, a sandboxed review agent and a `verify --sandbox` command can no longer connect to your machine's unix sockets or use its kernel keyrings. A daemon's socket outside the hidden directories used to answer them, and a login stored in a keyring could be read. Both now run under a system call filter, and a host that cannot load it refuses the launch instead of running without it. Writes into the credential directories `verify --sandbox` hides now fail too.

**Breaking on Linux:**

- A command or agent tool that makes a unix socket now gets `operation not permitted`: a test suite that serves one fails under `verify --sandbox`. For content you trust, `{"sandbox": {"verify_unix_sockets": true}}` or `{"sandbox": {"review_unix_sockets": true}}` in your settings opens the sockets, and every run that uses it warns.
- A user or group that only a directory daemon knows may no longer resolve to a name inside the sandbox.
- 32-bit programs and `io_uring` are unavailable inside it.
- `--sandbox` and sandboxed reviews need `seccomp` filtering, and amd64 or arm64.

`codex` keeps its own sandbox for reviews, which blocks its commands from unix sockets but not from the keyring.

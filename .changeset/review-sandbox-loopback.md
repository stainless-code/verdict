---
"@stainless-code/verdict": patch
---

A sandboxed review agent on macOS can no longer reach a service listening on the machine's own loopback: the review profile denies every connection to `127.0.0.0/8` and `::1`, so a prompt-injected diff cannot drive a local Docker API, a dev server, a database console, or a debugger port. Remote egress — the agent's model API — is unchanged. A model server bound to loopback stays reachable only if you list its port in settings: `{"sandbox": {"loopback_ports": [11434]}}` re-opens each listed port for review launches (`11434` is Ollama's default, LM Studio listens on `1234`), and a listed port is trusted — anything listening there is reachable by the agent. Only a JSON integer from 1 to 65535 is accepted; anything else refuses `bad-settings` before a review starts, naming the key. On Linux loopback stays reachable until the review sandbox gets its own network namespace (STA-539), which `SECURITY.md` now states.

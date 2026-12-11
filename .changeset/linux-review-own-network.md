---
"@stainless-code/verdict": minor
---

Linux review agents now run in their own network. In verdict's `bubblewrap` sandbox, a prompt-injected diff can no longer drive an agent to a service on your machine's loopback, to an abstract-namespace unix socket, or to a host that is not its model provider: the one way out is an HTTPS proxy verdict runs for each launch, and a warning names every destination it turned away. A listed name that resolves to your own machine, a link-local address, a cloud metadata address, or the shared `100.64.0.0/10` range is refused too. Your own HTTPS proxy, or `pi`'s `httpProxy` setting, is still used. `bubblewrap` stays the only requirement; without it installed every agent refuses `review-sandbox-unavailable`, `claude` included.

**Breaking on Linux:**

- Only `claude`, `codex`, `opencode`, and `pi` review there. Every other shipped agent refuses `review-sandbox-unavailable`. An agent you define in settings needs `egress_hosts`, naming its provider hosts, once its client honors `HTTPS_PROXY`.
- A model behind another host (a gateway or custom base URL, Bedrock, Vertex, another provider) must be listed: `{"sandbox": {"egress_hosts": ["llm.corp.example"]}}`. A remote endpoint that speaks only plain HTTP cannot be reached.
- A model server or other service on your own machine now needs its port under `sandbox.loopback_ports`, as on macOS. On Linux the port must be 1024 or higher: a lower one is accepted in settings but refuses `review-sandbox-unavailable` when the sandbox is built.
- A `bubblewrap` that is installed but cannot build the sandbox (restricted user or network namespaces, or a check that does not finish) now refuses every agent verdict sandboxes, `claude` included, which ran unsandboxed there before. So does an `HTTPS_PROXY` or `ALL_PROXY` that is not an `http` or `https` proxy, or that names an unspecified, link-local, or metadata address.

`codex` reviews in this sandbox too, so it gets the same network, and without `bubblewrap` it refuses. Passing `--allow-agent-shell --allow-unsandboxed-review` keeps codex's own sandbox instead, outside this one: no network namespace and no proxy, so it uses your network. If your arguments after `--` also set codex's sandbox or approvals, it runs with no sandbox of verdict's choosing. `--allow-unsandboxed-review` runs every other agent without any sandbox, for a pull request you trust.

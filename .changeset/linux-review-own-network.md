---
"@stainless-code/verdict": patch
---

Linux review agents now run in their own network. A prompt-injected diff can no longer drive an agent to a service on your machine's loopback, to an abstract-namespace unix socket, or to a host that is not its model provider: the one way out is an HTTPS proxy verdict runs for each launch, and a warning names every destination it turned away. A listed name that resolves to your own machine, a link-local address, or a cloud metadata address is refused too. `bubblewrap` stays the only requirement.

**Breaking on Linux:**

- Only `claude`, `codex`, `opencode`, and `pi` review there. Every other shipped agent refuses `review-sandbox-unavailable`. An agent you define in settings needs `egress_hosts`, naming its provider hosts, once its client honors `HTTPS_PROXY`.
- A model behind another host (a gateway or custom base URL, Bedrock, Vertex, another provider) must be listed: `{"sandbox": {"egress_hosts": ["llm.corp.example"]}}`. A remote endpoint that speaks only plain HTTP cannot be reached.
- A model server or other service on your own machine now needs its port under `sandbox.loopback_ports`, as on macOS, and the port must be 1024 or higher.
- A `bubblewrap` that cannot make network namespaces refuses every agent verdict sandboxes, and so does an `HTTPS_PROXY` or `ALL_PROXY` that is not an `http` or `https` proxy, or that names an unspecified, link-local, or metadata address.

`codex` keeps its own sandbox, so this network boundary does not apply to it. `--allow-unsandboxed-review` still runs a pull request you trust without any sandbox.

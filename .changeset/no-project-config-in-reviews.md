---
"@stainless-code/verdict": minor
---

A review no longer loads plugins, hooks, MCP servers, commands, agents, tools, skills or agent settings from the reviewed tree, for any agent. The review's copy of the tree leaves those paths out (the manual's "Review configuration" lists them); instruction files such as `AGENTS.md` stay, and changes to a left-out file are still reviewed from the diff. The launch's copy of the bundle leaves out the same paths. Review launches also set each agent's documented switch for project configuration, and the identity probe runs in an empty directory under your user cache directory with the environment a launch gets.

**Breaking:**

- A review that relied on the tree's own plugins, skills, agents, commands or settings no longer sees them. Put what your review needs in your user configuration.
- No review copy holds a `.env` or `.env.*` file, templates such as `.env.example` included, nor the tree's toolchain and version-manager files, virtual environments, installed packages or agent ignore files.
- An `autohand` review's copy also leaves out the package manifest and lockfiles, and an `autohand`, `fx` or `openclaw` one every `SKILL.md`.
- An identity probe (`bob`, `cortex`, `forge`, `fx`, `grok`, `kilo`, and agents you define with `probe_args`) refuses `agent-mismatch` without a user cache directory (`XDG_CACHE_HOME`, else `HOME`, or `LOCALAPPDATA` on Windows), or with one inside the checkout.
- Files in the listed paths are not in the review's copy, so a reviewer reads their changes from the diff rather than opening them.
- A launch refuses `agent-spawn-failed` when a directory above its copy holds one of those paths owned by another user. Remove it, or set `TMPDIR` to a private directory.
- On macOS and Linux, an identity probe or a launch verdict does not sandbox (`codex` in its own sandbox included: its default on macOS, and on Linux with `--allow-agent-shell` and `--allow-unsandboxed-review`) refuses when another user can write to a directory above the one it starts in, through a shared group such as `staff` or `users` included. A shared temp directory such as `/tmp` moves that launch's copy under your user cache directory; if that is shared too, set `XDG_CACHE_HOME` or `TMPDIR` to a private directory.

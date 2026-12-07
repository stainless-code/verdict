---
"@stainless-code/verdict": minor
---

A review no longer loads plugins, hooks, MCP servers, commands, agents, tools, skills or agent settings from the reviewed tree, for any agent. The review's copy of the tree leaves those paths out (the manual's "Review configuration" lists them); instruction files such as `AGENTS.md` stay, and changes to a left-out file are still reviewed from the diff. Review launches also set each agent's documented switch for project configuration, and the identity probe runs in an empty directory.

**Breaking:**

- A review that relied on the tree's own plugins, skills, agents, commands, settings or `.env` files no longer sees them. Put what your review needs in your user configuration.
- Files in the listed paths are not in the review's copy, so a reviewer reads their changes from the diff rather than opening them.
- A launch refuses `agent-spawn-failed` when a directory above its copy holds one of those paths owned by another user. Remove it, or set `TMPDIR` to a private directory.

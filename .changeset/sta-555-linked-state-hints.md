---
"@stainless-code/verdict": patch
---

A review launch that stops because the agent's state is linked, as dotfile managers such as stow or chezmoi can leave it, now refuses with `seed-path-unsafe` and a message that names the path and how to fix it, instead of `agent-spawn-failed` with advice to check the agent binary. This covers a linked state directory (`~/.codex`, or the one `CODEX_HOME` or `PI_CODING_AGENT_DIR` names), a linked or non-directory folder on the way to a login file, a linked `opencode.db` or write-ahead log, and a directory, FIFO, or socket where a login file, configuration file, or database should be. The `try:` line for `seed-path-unsafe` now points at the fix in the message. Inside verdict's review sandbox, a linked `XDG_DATA_HOME`, `XDG_STATE_HOME`, or `CODEX_HOME` value still refuses with `review-sandbox-unavailable`.

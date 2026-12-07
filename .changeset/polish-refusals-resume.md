---
"@stainless-code/verdict": patch
---

The codex configuration seeded into a review launch now follows every value to its end: a setting after a quoted bracket, a comment, or a multi-line string is no longer lost, and nothing spelled inside a string, array, or inline table becomes a setting of its own.

Target refusals now name only the arguments the verb you ran accepts: a verb that takes no `--provider`, `threads resolve` included, is no longer told to pass one, and a verb that takes only a repository is no longer offered a pull request number. The same holds for the `try:` line under each refusal.

A stopped two-finder execution is offered `run --resume` only while what the bundle can prove still matches the interrupted run: its diff, captured state, context, threads, prompts, and head. A moved input is named with a fresh run instead, and one that cannot be read is named for you to restore, by `gate` and `run --resume` alike. A `provenance.json` that records no `prompts_hash` counts as unreadable. The agent, its launch definition, and the pass-through arguments are still checked by `--resume` itself.

The `bad-root` refusal's `try:` line now names the verb you ran — `dashboard`, `acp`, or `lsp` — instead of another verb.

On Windows, a launch whose job object cannot be created, or cannot take the process, now refuses with the Win32 error instead of running without the tree kill a cancel relies on. On every platform, a descendant that outlives its leader and holds the output pipe is ended when the context ends, so the run returns promptly instead of waiting out the pipe drain with the descendant still running.

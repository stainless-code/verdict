---
"@stainless-code/verdict": patch
---

A codex configuration seeded into a review launch no longer treats the contents of a multi-line string or a multi-line array as configuration: a table header or a model line spelled inside one is dropped with the value that holds it, instead of reaching the review as a setting of its own.

Target refusals now name only the arguments the verb you ran accepts: a verb that takes no `--provider` is no longer told to pass one, and a verb that takes only a repository is no longer offered a pull request number. The same holds for the `try:` line under each refusal.

A stopped two-finder execution is offered `run --resume` only after the bundle still passes resume planning: when an input such as the fetched diff has moved since the interrupted run, the refusal and the `report --check` gate name the moved input and offer a fresh run instead of a resume that would refuse.

The `bad-root` refusal's `try:` line now names the verb you ran — `dashboard`, `acp`, or `lsp` — instead of another verb.

On Windows, a launch whose job object cannot be created now refuses instead of running without the tree kill a cancel relies on. On every platform, a descendant that outlives its leader and holds the output pipe is ended when the context ends, so the run returns promptly instead of waiting out the pipe drain with the descendant still running.

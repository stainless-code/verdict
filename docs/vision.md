# verdict — vision

## What it is

`verdict` is local, on-demand PR review for any coding agent. You point it at a pull
request; it reads the complete diff, investigates with evidence-graded findings, and posts
exactly one review — to GitHub, GitLab, or Forgejo — then stops. The agent reviews; the
host's own CLI (`gh`, `glab`, or `curl`) does host I/O. Verdict has no server, no daemon and
no accounts of its own; the agent sends the diff to its model. A local view is opt-in
(`verdict serve`): it binds loopback by default and `--host` is the only way it leaves the
machine. On loopback, local triage is on by default behind its token, CSRF, Host, and Origin
guards (`--read-only` removes every write) and posting to a host stays a separate opt-in
(`--allow-post`); on any other bind it serves read-only, because a write would cross plain
HTTP.

One sentence: **PR reviews with receipts.**

Its review core descends from Pullfrog's open-source action — the review prompt, not its
harness wrapping; its discipline borrows from clawpatch and pstack — credited, not hidden
(see [`NOTICE.md`](../NOTICE.md)).

## Public narrative

The pains, the answers, the refusals, the concessions, and the competition table
live on the docs site, which owns that wording:

- what it is, and what it can't know → [`introduction.mdx`](../apps/docs/content/start/introduction.mdx)
- the principles, and what each one means → [`principles.mdx`](../apps/docs/content/concepts/principles.mdx)
- next to other ways to review → [`compare.mdx`](../apps/docs/content/compare.mdx)

This file keeps the essentials: what the thing is and where its craft comes from.

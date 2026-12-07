---
"@stainless-code/verdict": minor
---

On Linux, a credential created or replaced while a review or `verify --sandbox` runs now stays out of the sandbox, as it already did on macOS: a login you do in another terminal, a token a tool writes, a key file saved over. Three cases stay open: a directory above a credential path that is outside your homes and that you neither own nor can write is bound from the host, and only another user can replace what it holds; a credential linked or moved, alone or with a directory above it, deeper inside a directory that is bound whole is seen (as it is on macOS, whose rules name paths); and a credential first written after the launch was planned and moved, not linked, onto a shown path before `bwrap` mounts it is shown. verdict no longer creates empty `opencode` directories in your home to get there.

A review launch no longer copies a login or configuration file that has a second hard link, which could hand an agent a different file under that name, and a path swapped while it is being read is no longer followed. A seed that is oversized, unreadable, or keeps changing now says so and what to do, instead of suggesting you check the agent binary.

**Breaking:**

- A hard-linked login, configuration file, or `opencode` database refuses `seed-path-unsafe`. Replace it with a copy of its own.
- On Linux, a home or credential directory you can enter but not list, or credential-holding directories with more than 1500 entries between them (or entry paths too long to pass on), refuses the launch and names what to fix.
- On Linux, a sandboxed launch refuses when the checkout, a `verify.share` directory, or an agent state path that must be writable or shared would show a credential store, and when a hard link to a credential file sits beside it.
- On Linux, a launch refuses, with nothing run, when something is relinked or swapped while its sandbox is being built so that it would show something else than planned, or a credential under another name. Saving over a file does not refuse.
- On Linux, a launch also refuses when a directory inside a credential store that you own or can write cannot be read, or when your user cannot read its own processes under `/proc`.
- On Linux, a file you add to your home, or save by renaming over, while a sandboxed launch runs is not seen inside it.

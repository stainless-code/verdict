---
"@stainless-code/verdict": minor
---

On Linux, a credential created or replaced while a review or `verify --sandbox` runs now stays out of the sandbox when it is written to a credential path verdict hides, as it already did on macOS: a login you do in another terminal, a token a tool writes, a key file saved over. Any other file the sandbox shows stays live, so a token a host process writes into one of those in place is seen. verdict no longer creates empty `opencode` directories in your home to get there.

Three cases are still seen inside the sandbox:

- A directory outside your home that you neither own nor can write, such as one root owns, is mounted live, so a credential another user adds there during a launch shows.
- A credential linked or moved, alone or with a directory above it, into a directory the sandbox shows as it is (the checkout, say) shows. macOS has the same limit, because its rules name paths.
- A credential first written after the launch was planned, then renamed (not linked) onto a path the sandbox shows, shows, because a rename looks like a save.

A review launch no longer copies a login or configuration file that has a second hard link, which could hand an agent a different file under that name, and a path swapped while it is being read is no longer followed. A seed that is oversized, unreadable, or keeps changing now says so and what to do, instead of suggesting you check the agent binary.

**Breaking:**

- A hard-linked login, configuration file, or `opencode` database refuses `seed-path-unsafe`. Replace it with a copy of its own.
- On Linux, a home or credential directory you can enter but not list, or credential-holding directories with more than 1500 entries between them (or entry paths too long to pass on), refuses the launch and names what to fix.
- On Linux, a sandboxed launch refuses when the checkout, a `verify.share` directory, or an agent state path that must be writable or shared would show a credential store, and when a hard link to a credential file sits beside it.
- On Linux, a launch refuses, with nothing run, when a path is relinked or swapped while its sandbox is being built, so that the sandbox would show something other than planned or a credential under another name (`review-sandbox-unavailable`, or `sandbox-unavailable` from `verify`). Nothing needs changing: run it again, and if it keeps refusing, something on your machine is relinking those paths. Saving over a file does not refuse.
- On Linux, a launch also refuses when a directory inside a credential store that you own or can write cannot be read, or when your user cannot read its own processes under `/proc`.
- On Linux, a file you add to your home, or save by renaming over, while a sandboxed launch runs is not seen inside it.

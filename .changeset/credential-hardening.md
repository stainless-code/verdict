---
"@stainless-code/verdict": minor
---

On Linux, a credential created or replaced while a review or `verify --sandbox` runs now stays out of the sandbox, as it already did on macOS: a login you do in another terminal, a token a tool writes, a key file saved over. verdict no longer creates empty `opencode` directories in your home to get there.

A review launch no longer copies a login or configuration file that has a second hard link, which could hand an agent a different file under that name, and a path swapped while it is being read is no longer followed. A seed that is oversized, unreadable, or keeps changing now says so and what to do, instead of suggesting you check the agent binary.

**Breaking:**

- A hard-linked login, configuration file, or `opencode` database refuses `seed-path-unsafe`. Replace it with a copy of its own.
- On Linux, a home or credential directory you can enter but not list, or credential-holding directories with more than 1500 entries between them, refuses the launch and names what to fix.
- On Linux, a file you add to your home, or save by renaming over, while a sandboxed launch runs is not seen inside it.

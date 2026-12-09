---
"@stainless-code/verdict": patch
---

Review and `verify --sandbox` launches can no longer read other agents' saved logins. Every catalog agent now declares the files it keeps logins and keys in, with the variables that move them, and both sandboxes hide them. The manual lists them under "Agent login files", and says which agents' sign-in has been run live inside the review sandbox.

A reviewing agent still reads its own login, with three exceptions: `~/.gemini/oauth_creds.json` and `~/.config/github-copilot` stay hidden from `gemini` and `copilot` themselves, and `codex`, `opencode` and `pi` sign in from a throwaway copy, so their originals are hidden too. The manual lists the rest.

**Breaking:**

- An agent you define in settings reads none of the listed files. _Migrate:_ give it its key through the environment.
- A command under `verify --sandbox` can no longer read the listed files, `~/.env` among them. _Migrate:_ pass a variable it needs with `--env-allowlist <name>` rather than reading it from a saved login.

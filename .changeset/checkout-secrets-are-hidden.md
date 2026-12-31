---
"@stainless-code/verdict": patch
---

In the review sandbox an agent can no longer read the secret files of your checkout.

An agent works in a copy of your repository, but a tool that takes an absolute path could read the checkout itself, and there also the files that git ignores, such as the `.env` with your live keys. No version prevented this. The sandbox now hides the files there that verdict withholds as secrets (`.env`, `id_rsa`, `*.pem`, `credentials.json`, `.npmrc`, `*.tfstate`, and the others of the built-in rules) in every folder and every worktree of the repository, and the review folders in `.verdict/state`, which keep the raw diffs.

- The agent's own data and settings, certificates that a variable such as `NODE_EXTRA_CA_CERTS` names, and a login that `GOOGLE_APPLICATION_CREDENTIALS` names stay readable. So does the top folder of the checkout that the agent is installed in: all of `node_modules` for one that npm installed there. If your agent signs in with another file of these names inside the checkout, move that file out of it.
- A review refuses `review-sandbox-unavailable` when it cannot hide such a file of yours. That can happen on Linux only, where there is room to cover about 2,500 of them one by one, or where looking through the checkout takes more than 20 seconds. The message says what to do.
- Without the sandbox nothing is hidden: with `--allow-unsandboxed-review`, on Windows, and for `codex` on macOS, which has only its own sandbox.
- An agent with a shell (`--allow-shell`) can still read what was once committed from the history in `.git`. The manual lists the other limits under "Review sandbox".
- `verdict verify --sandbox` is unchanged, since your tests may need these files.
- In a checkout of 100,000 files this adds some tenths of a second to a review.

---
"@stainless-code/verdict": minor
---

`verdict init` no longer replaces what your team wrote. `--yes` keeps your settings, rules and CI file, and only adds settings and starter rules that are missing. `--force` replaces, and prints every line that gets lost first: with `--ci` the CI file alone, without it the `.verdict/` files. `--force` writes the agent, key name and comment trigger your flags name, and prints the command that keeps those of the old file. With `--ci`, `init` leaves existing `.verdict/` files alone. When `init` refuses, it says what it would change, and a file it cannot read never costs you the others.

`init` writes no `budget_usd` any more. The limit it wrote without asking counted for every developer and refused normal local reviews. Remove it from `.verdict/config.json` if you did not choose it. `init --json` loses the `budget_usd` field. The Go SDK's `InitRequest` gets `Force`. The MCP `init` tool has none: an agent can add to your settings but not replace them.

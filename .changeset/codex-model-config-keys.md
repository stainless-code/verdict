---
"@stainless-code/verdict": patch
---

A `codex` review now keeps codex's own `--sandbox workspace-write` when you pass a model or connection setting after `--`, as in `-- -c model_reasoning_effort=high`, so you no longer need a separate `CODEX_HOME` to set the reasoning effort. The keys that pass are the ones the review's copy of your `config.toml` keeps (model, provider and connection settings), spelled `-c key=value` or `--config key=value` with a bare value or one quoted string. Every other override, spelling, table or array value, and `--profile` still counts as deciding codex's sandbox, as before. `verdict run --print` also accepts the model ones (`model`, `model_provider`, and the reasoning, verbosity and token-limit settings); it still refuses connection settings, whose values can carry credentials.

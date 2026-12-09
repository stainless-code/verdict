# Verdict for Zed

Runs [`verdict lsp`](https://stainless-code.com/verdict) in [Zed](https://zed.dev):
review findings show as diagnostics, hover cards and quick fixes in the files
they are about. The extension is a window onto verdict; every finding and
decision is verdict's own output.

It runs the `verdict` you installed and never downloads one. It makes no
network request, reads no credential, and sends no telemetry.

## Setup

[Install verdict](https://github.com/stainless-code/verdict#install), then
install this extension. Until it is published in Zed's extension registry, use a
dev extension: run `zed: install dev extension` (or press Install Dev Extension
on the Extensions page) and select this directory. Zed compiles it to
`wasm32-wasip2`, so Rust must come from [rustup](https://rustup.rs).

## The binary

The extension resolves it in this order:

1. `lsp.verdict.binary.path` in Zed's `settings.json`, with the optional
   `arguments` and `env` beside it.
2. `verdict` on the worktree's `PATH`.
3. Otherwise it stops with an error that says to install verdict and links the
   install docs.

```json
{
  "lsp": {
    "verdict": {
      "binary": {
        "path": "/path/to/verdict",
        "arguments": ["lsp"],
        "env": {}
      }
    }
  }
}
```

Without `arguments` the server starts as `verdict lsp`. `arguments` you set
replace that argv, so keep `lsp` first.

## Languages

Zed attaches a server per language, so `extension.toml` lists the common
languages Zed ships, each by its `name` in that language's `config.toml`.
A language not on the list gets no verdict server; add its name to
`extension.toml` to cover it.

## Development

The crate builds with the toolchain `rust-toolchain.toml` pins:

```sh
cargo fmt --check
cargo clippy --locked --all-targets --target wasm32-wasip2 -- -D warnings
cargo test --locked --lib
cargo build --locked --release --target wasm32-wasip2
```

The resolution logic is a pure function with unit tests, so `cargo test` needs
no Zed. The CI job `Zed extension` runs the same four commands.

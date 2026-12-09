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

Zed opens every worktree in Restricted Mode, which starts no language server,
so verdict starts only after you trust the worktree
([Zed and trusted worktrees](https://zed.dev/docs/worktree-trust)).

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

Without `arguments`, or with an empty list, the server starts as `verdict lsp`.
`arguments` you set replace that argv, so keep `lsp` first. A path left blank
counts as unset. If Zed cannot read the `lsp.verdict` settings, the error says
so instead of reporting a missing install.

## Languages

One `verdict lsp` process per worktree serves every language, but Zed only
attaches it to the languages `extension.toml` lists, each by its `name` in that
language's `config.toml`. C, C++, CSS, Go, JavaScript, JSON, JSONC, Markdown,
Python, Rust, Shell Script, TSX, TypeScript and YAML are built into Zed. The
rest (C#, Dart, Elixir, HTML, Java, Kotlin, Lua, PHP, Ruby, SQL, Svelte, Swift,
TOML, Vue.js, Zig) exist only once you have installed that language's
extension; a listed name for a language you do not have is harmless.

Findings show in the listed languages you have. A file in any other language
gets no diagnostics from this extension, and nothing says why; add the
language's name to `extension.toml` to cover it.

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

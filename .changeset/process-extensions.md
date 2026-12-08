---
"@stainless-code/verdict": minor
---

Verdict can now run external programs you allow, under a versioned JSON protocol ([process extensions](https://github.com/stainless-code/verdict/blob/main/docs/extensions.md)). Nothing runs unless you list it in your settings file by absolute path and `sha256`, and ask for it with `fetch --evidence <name>` or `fetch-local --evidence <name>`. A program runs in the OS sandbox with the network denied, a read-only view of the reviewed content, a scrubbed environment, and bounded time, CPU, memory and output. Shared memory that the memory limit cannot count is refused. Its results reach the reviewer as unverified candidates, never as findings. Linux (bubblewrap) and macOS only.

`verdict extension test <name>` checks a program against the protocol.

**Breaking:** the Opengrep pilot in `contrib/scanner-evidence/` is now an evidence extension. `scan.py` is removed: install `verdict-evidence-opengrep`, list it, and pass `--evidence opengrep`. It writes `extension-evidence.json` in the bundle instead of `x-scanner.json` and `x-scanner.md`.

A program and its tools run from verified private copies, so each must be one self-contained file, in a place only you can write.

On macOS, a process that a sandboxed review, verify command or extension leaves behind is now killed even after it starts its own session.

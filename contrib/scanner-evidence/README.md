# Opengrep evidence extension

`verdict-evidence-opengrep` runs [Opengrep](https://github.com/opengrep/opengrep)
over the reviewed content and returns what its rules match, as candidates. It is
a [Verdict evidence extension](../../docs/extensions.md): a separate program you
install and list yourself. Verdict does not bundle it, discover it, or run it
unless you list it and ask for it.

Requirements: Linux with bubblewrap or macOS, Python 3.9+ at
`/usr/bin/python3`, and **Opengrep 2.0.0**, downloaded and verified by you. Any other engine version gives an
`incomplete` result. Opengrep is LGPL-2.1; the starter rules are MIT
([`rules/LICENSE`](rules/LICENSE)) and live inside the program. No registry rules
are included.

## Install

Copy the program and the engine's release binary somewhere outside any checkout
you review, where no other user can write, then record both files' digests in
your settings file (`~/.config/verdict/settings.json`):

```sh
mkdir -p ~/.local/libexec
install -m 755 contrib/scanner-evidence/verdict-evidence-opengrep ~/.local/libexec/
install -m 755 path/to/the/downloaded/opengrep ~/.local/libexec/opengrep
shasum -a 256 ~/.local/libexec/verdict-evidence-opengrep ~/.local/libexec/opengrep
```

Verdict runs verified copies of both. The engine therefore has to be one
self-contained file, as the release binary is, not a package manager's wrapper
script. The program is a Python script, and its interpreter is not pinned: the
first line names `/usr/bin/python3`, so edit that line to the absolute path you
trust before you record the digest. On macOS, use the path that
`xcrun -f python3` prints: `/usr/bin/python3` is a stand-in there that looks for
the real one, which adds seconds to each start in Verdict's sandbox.

```json
{
  "extensions": {
    "opengrep": {
      "kind": "evidence",
      "path": "/home/you/.local/libexec/verdict-evidence-opengrep",
      "sha256": "<digest of the program>",
      "tools": {
        "opengrep": {
          "path": "/home/you/.local/libexec/opengrep",
          "sha256": "<digest of the engine>"
        }
      }
    }
  }
}
```

```sh
verdict extension test opengrep
verdict fetch-local acme/app work --evidence opengrep
verdict fetch <owner/repo> <pr> --evidence opengrep
```

## What a result means

A match is a candidate for the reviewer to check, never a reproduced bug. **A
clean scan never means safe**: the four starter patterns cover a few Go and
JavaScript/TypeScript hazards, with false positives expected.

The result is `incomplete`, with the reason, when the engine is missing or the
wrong version, fails, runs out of time or reports errors, when it scans nothing,
when any changed file was not scanned (an unsupported language counts), when a
match falls outside the shipped rules, or past 100 matches. Read the status even
when candidates are present.

Each candidate carries a rule id, a location and this program's own fixed
message. The engine's messages, source snippets, metavariables and dataflow
traces are never repeated, because they can hold secrets. `nosem` comments in the
reviewed content are ignored. Verdict denies the network, so the engine can send
nothing.

`python3 contrib/scanner-evidence/test_scan.py` checks the program against a stub
engine, offline. It does not validate the real engine.

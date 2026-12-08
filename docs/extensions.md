# Process extensions

An extension is a separate program Verdict runs to gather something it cannot
gather itself. Verdict talks to it in JSON over standard input and output, under
a versioned protocol. There are no Go plugins, no lookup on `PATH`, and nothing
runs by default.

This page is the contract for **protocol version 1**: how you allow a program,
what it can reach, and what it reads and prints.

## Kinds

A program is named `verdict-<kind>-<name>`.

| Kind       | What it returns                    | Status                         |
| ---------- | ---------------------------------- | ------------------------------ |
| `evidence` | Candidate locations for the review | Runs with `--evidence <name>`  |
| `host`     | A code host's pull request data    | Specified below, not yet wired |
| `context`  | Reference documents for the review | Specified below, not yet wired |

Verdict accepts only `evidence` entries today. A `host` or `context` entry
refuses `bad-settings`.

## Allow a program

The allowlist is `extensions` in your personal settings file
(`${XDG_CONFIG_HOME:-$HOME/.config}/verdict/settings.json`). A repository cannot
add to it.

```json
{
  "extensions": {
    "opengrep": {
      "kind": "evidence",
      "path": "/home/you/.local/libexec/verdict-evidence-opengrep",
      "sha256": "<64 lowercase hex characters>",
      "tools": {
        "opengrep": {
          "path": "/home/you/.local/libexec/opengrep",
          "sha256": "<digest>"
        }
      },
      "timeout_seconds": 300,
      "cpu_seconds": 120,
      "memory_mib": 2048
    }
  }
}
```

| Key               | Meaning                                                                  |
| ----------------- | ------------------------------------------------------------------------ |
| `kind`            | `evidence`                                                               |
| `path`            | Absolute, clean path. Its file name must be `verdict-<kind>-<name>`      |
| `sha256`          | The digest you recorded for that file                                    |
| `tools`           | Other programs the extension runs, each with its own `path` and `sha256` |
| `timeout_seconds` | Wall-clock limit, 1 to 1800, default 300                                 |
| `cpu_seconds`     | CPU time per process, 1 to 1800, default 120                             |
| `memory_mib`      | [Memory](#memory) of the whole process tree, 64 to 16384, default 2048   |

A name is lowercase letters, digits and hyphens, up to 64 characters. The file
holds at most 32 extensions of 16 tools each.

A path inside the reviewed checkout refuses `extension-invalid`. So does one
another user could replace: the file, or a directory above it or above a link on
the way to it, is writable by someone else, by its mode or its access list. A
package manager's directory that a whole group can write is one of those. A
group counts as only yours on Linux alone, where the system can list all of its
members and finds nobody else; the manual's Review configuration says when.

Each run copies the program and every tool into a private directory under your
cache (`~/Library/Caches/verdict/extensions` on macOS,
`${XDG_CACHE_HOME:-~/.cache}/verdict/extensions` on Linux), hashes the copies and
runs only those. A copy that differs refuses `extension-digest-mismatch`, and a
file replaced later is not run. A cache directory that is inside the checkout or
writable by another user refuses `extension-sandbox-unavailable`.

So **the program and each tool must be a single self-contained file**: what one
loads from beside itself is not in the copy. A script's interpreter and the
libraries it loads are not pinned. Name the interpreter by absolute path on the
script's first line, which the script's digest covers.

## Run it

```sh
verdict extension test opengrep          # conformance kit
verdict fetch <owner/repo> <pr> --evidence opengrep   # repeatable
verdict fetch-local acme/app work --evidence opengrep
```

`--evidence` is a CLI flag only. The MCP server and the Go and TypeScript clients
cannot ask for a program to be run. It refuses `bad-flags` beside `--preview`,
and beside `fetch-local --scan`.

## What the program can reach

The program runs in the same OS sandbox Verdict uses for reviews: Seatbelt on
macOS, bubblewrap on Linux. Other systems refuse
`extension-sandbox-unavailable`, and so does a sandbox that does not work. A
program is never run unsandboxed.

- **No network.** On Linux it can open no Unix socket either, so a service
  listening on one is out of reach, and `io_uring` and the kernel keyrings are
  refused. `amd64` and `arm64` only.
- **A read-only view of the reviewed content** as its working directory: the pull
  request's head commit, the local head, the working tree's content, or the staged
  index. A pull request's head commit must already be in your clone.
- Files your review withholds from the model are not in the view: excluded paths,
  secret-adjacent paths and your `privacy` globs. Neither are links, submodules,
  or files over 8 MiB. A view over 100,000 files or 1 GiB refuses
  `extension-content-unavailable`.
- **One private writable directory**, removed after the run. On Linux it must be
  on disk, not on a memory filesystem, or the run refuses
  `extension-sandbox-unavailable`; `XDG_CACHE_HOME` moves it.
- **It cannot read** your checkout, its other worktrees or git directory, the
  shared temporary directories, Verdict's own cache, or the credential files and
  agent logins the review sandbox hides, with the files beside one whose names
  start with its name.
- It **can** read the other files your account can read. On macOS it can also
  read the environment of your
  [other processes](https://github.com/stainless-code/verdict/blob/main/docs/manual.md#other-processes-environments-on-macos), and the
  run warns when Verdict's own environment carries a secret-named variable, such
  as `GH_TOKEN`, with a value of at least 8 bytes. That check goes by name and
  length: a credential inside `DATABASE_URL`, or a `GH_TOKEN` shorter than 8
  bytes, does not trigger it, and it never looks at your other processes. Allow
  only programs you would run yourself.

The environment holds exactly `PATH`
(`/usr/bin:/bin:/usr/sbin:/sbin:/usr/local/bin`), `HOME`, `TMPDIR`, `TMP`,
`TEMP`, `XDG_CACHE_HOME` and `LC_ALL`. Nothing is inherited from yours.

## Limits

| Limit                   | Value                          | Past it           |
| ----------------------- | ------------------------------ | ----------------- |
| Wall clock, CPU, memory | The entry's                    | `extension-limit` |
| Standard output, error  | 1 MiB each                     | `extension-limit` |
| Size of one file        | 512 MiB (1 GiB in some shells) | `extension-limit` |
| Candidates              | 200                            | `extension-limit` |
| `reason`, `message`     | 500 characters                 | `extension-limit` |
| `rule_id`               | 200 bytes                      | `extension-limit` |

Nothing is cut to fit: over a cap, the whole run refuses. CPU time is per
process, so a forking extension multiplies it. The file limit applies to each
file, not to their total.

To cancel, Verdict signals the program's process group with `SIGTERM`, then
`SIGKILL` two seconds later. A program that leaves processes behind refuses
`extension-failed`, and they are killed, including one that started its own
session. A run whose memory cannot be measured is stopped and refuses
`extension-sandbox-unavailable`.

### Memory

The limit counts what the program's processes hold: on Linux their resident and
swapped pages, on macOS each one's resident pages or physical footprint,
whichever is larger. It is sampled about every 100 milliseconds, so a short spike
can pass unseen.

Memory that can stay allocated while no process holds its pages cannot be counted,
so the sandbox refuses it. A program that needs it gets an error from the call:

| System | Refused                                                                                                                                                                                                                           |
| ------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Linux  | `memfd_create`, `memfd_secret`, System V shared memory, queues and semaphores, shared anonymous and huge-page mappings, `vmsplice`, writing under `/dev` (`/dev/shm` too), keeping a capability, new user namespaces and mounting |
| macOS  | Creating or writing POSIX shared memory, using System V shared memory, queues and semaphores, and Mach memory entries                                                                                                             |

On Linux `/dev/zero` is `/dev/full`: it reads as zeros, it cannot be mapped as
shared memory, and a write to it fails. Without `/dev/shm` there are no POSIX
named semaphores, so Python's `multiprocessing` locks fail too.

Not counted:

- On both, what the kernel holds for the program, such as data waiting in pipes
  and sockets, and on Linux the file cache of what it writes to disk.
- On macOS, memory sent in a Mach message that has not been received. The
  sandbox cannot refuse it, so a program written to evade the limit can.
- On macOS, empty System V objects, which can be created and can outlive the run.

## Protocol version 1

Messages are UTF-8 JSON objects, one per line. Verdict writes its two lines and
closes standard input. The program writes its two lines and exits 0.

### Verdict to the program

```json
{"type":"hello","kind":"evidence","name":"opengrep","protocol_versions":["1"],"limits":{"timeout_seconds":300,"cpu_seconds":120,"memory_mib":2048,"max_output_bytes":1048576,"max_candidates":200}}
{"type":"request","method":"scan","params":{"view":"/abs/view","changed":[{"path":"a.go","ranges":[[3,9]]}],"tools":{"opengrep":"/abs/run/bin/tools/opengrep/opengrep"}}}
```

`tools` gives the path of this run's copy of each tool. `changed` lists the
changed files and their changed lines on the new side. Paths
are relative to the view and use `/`. A changed file can be missing from the view.

A program **must ignore fields it does not know**, so Verdict can add some within
version 1.

### The program to Verdict

```json
{"type":"hello","protocol_version":"1","kind":"evidence","name":"opengrep","version":"opengrep 2.0.0","methods":["scan"]}
{"type":"result","status":"complete","candidates":[{"rule_id":"go.insecure-tls","path":"a.go","start_line":3,"line":4,"severity":"informational","message":"TLS certificate verification is disabled."}]}
```

Verdict reads this strictly, because it is untrusted: an unknown or repeated key,
a third line, or a wrong type refuses `extension-bad-output`.

- **Handshake.** `protocol_version` must be one Verdict offered. `kind` and `name`
  must match the settings entry, and `methods` must include the requested one.
  Otherwise Verdict refuses `extension-protocol-mismatch`. `version` is 1 to 100
  bytes naming the program's release.
- **`status`** is `complete` or `incomplete`. Report `incomplete`, with a
  `reason`, whenever you cannot vouch for the whole scan: a missing tool, a file
  you did not read, an engine error. Candidates may accompany it.
- **Candidates.** `path` must be a file in the view and `line` a line it has.
  `start_line` is optional. `severity` is `critical`, `important` or
  `informational`.

### Errors

Instead of its result, a program can print one error after the hello:

```text
{"type":"error","code":"no-engine","message":"the engine is not installed"}
```

It refuses `extension-failed`. A program that speaks none of the offered versions
prints this as its **only** line, which refuses `extension-protocol-mismatch`:

```text
{"type":"error","code":"unsupported-protocol","message":"this program speaks version 2"}
```

A non-zero exit refuses `extension-failed`, quoting the redacted end of standard
error.

## What happens to the results

Each candidate is a place to look, never a verified finding. Verdict does not add
it to the findings store or let it affect a gate. **A clean or empty scan never
means safe.**

- Text is redacted for secrets and control characters before it is stored.
- `changed_hunk` is Verdict's own reading of the diff, not the program's claim. A
  `complete` result becomes `incomplete` when a changed file was not in the view.
- The bundle gets `extension-evidence.json`: the content tree, and for each
  program its digest, tool digests, version, status, reason and candidates.
- The reviewing agent gets each report in `context.txt` as untrusted reference
  material, under the source `extension:<name>`.

An `incomplete` result is a warning, and the fetch succeeds. Every refusal stops
the fetch. A later fetch without `--evidence` removes the earlier report.

## Conformance kit

`verdict extension test <name>` runs a listed program, in the sandbox and under
its limits, over small sample content:

| Case              | The program must                                                |
| ----------------- | --------------------------------------------------------------- |
| `scan`            | Answer an ordinary scan with a valid result                     |
| `no-changes`      | Answer a scan with no changed file                              |
| `awkward-names`   | Read files whose names look like flags or hold spaces           |
| `later-fields`    | Ignore fields it does not know                                  |
| `absent-file`     | Report `incomplete` for a changed file not in the view          |
| `unknown-version` | Answer `unsupported-protocol` to a version it lacks             |
| `unknown-method`  | Answer its hello, then an error, to a method it lacks           |
| `no-request`      | Get no request: exit 0, or print an error, but report no result |

A failed case refuses `extension-nonconformant`. The kit checks how a program
behaves, not whether its findings are right.

## Specified kinds, not yet wired

These shapes are reserved so a program can be designed against them. Verdict runs
neither, and the details can change before it does. Both use the same envelope,
handshake, errors, limits and sandbox as `evidence`, with the differences below.

### `host`

Method `fetch`, for a code host Verdict does not read itself.

```json
{"type":"request","method":"fetch","params":{"repository":"group/project","number":"12","input":"/abs/input","tools":{}}}
{"type":"result","status":"complete","pull_request":{"title":"…","body":"…","author":"…","base_sha":"…","head_sha":"…","base_ref":"…","head_ref":"…"},"diff_path":"diff.patch"}
```

The network stays denied. Verdict will fetch with the host's own CLI under your
configuration, put the responses in `input`, and the program will translate them.
`diff_path` names a file the program wrote in its private directory. A `host`
program never posts: it is read-only.

### `context`

Method `collect`, for documents the reviewer should have beside the diff.

```json
{"type":"request","method":"collect","params":{"view":"/abs/view","changed":[],"tools":{}}}
{"type":"result","status":"complete","documents":[{"title":"…","source":"…","body":"…"}]}
```

Each document would join `context.txt` as untrusted reference material, under the
same size caps as `--context`.

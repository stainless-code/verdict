# @stainless-code/verdict client (TypeScript)

A thin, dependency-free wrapper over the `verdict` binary you already
installed. It spawns `verdict <verb> … --json`, reads exactly one envelope
from stdout, and maps the documented exit codes (0/1/2/3) to typed errors. It
reimplements no verb, starts no server, and downloads nothing. The wire
contract it wraps, the binary's `--json` envelope plus the published JSON
Schemas, is versioned separately (`schema_version: "1"`); both follow the
manual's [pre-1.0 stability rule](https://github.com/stainless-code/verdict/blob/main/docs/manual.md#stability-before-10).

## Install

One install carries both the binary and the client:

```sh
npm i @stainless-code/verdict
```

```ts
import { createClient } from "@stainless-code/verdict/client";
```

The binary is resolved as `VERDICT_BIN` → the platform package installed
alongside the wrapper → `PATH`. It is never auto-installed; a miss throws
`VerdictSpawnError` with the repair command.

## Quickstart

```ts
import {
  createClient,
  VerdictRefusalError,
} from "@stainless-code/verdict/client";

const verdict = createClient({ cwd: "path/to/repo" });

const report = await verdict.report(["acme/app", "4243"]);
console.log(report.data.verdict.open, "open findings");

const record = await verdict.record(["acme/app", "local-demo"]);
console.log(record.data.findings.open, "recorded");

try {
  await verdict.report(["acme/app", "9999"]);
} catch (error) {
  if (error instanceof VerdictRefusalError) {
    console.log(error.code); // "missing-findings"
    console.log(error.hint); // "try: ..."
  }
}
```

Every verb method returns its own data profile, generated from the `$defs` in
`envelope.schema.json` (`report` → `ReportData`, `ready` → `ReadyData`,
`fetch-local` → `FetchLocalData`, …). `DataFor` maps each wire verb to its
profile, so a helper can take `DataFor["trend"]` instead of restating the
shape:

```ts
import type { DataFor } from "@stainless-code/verdict/client";

function openFindings(data: DataFor["trend"]): number {
  return data.by_status.open;
}
```

Each profile allows extra properties, so a newer binary's additive key is
readable without a client release. `client.run("upgrade", [...])` reaches any
verb, including future ones, and returns `Envelope<unknown>` until that verb
has a profile.

Building a client in another language? [Verdict in another language](https://stainless-code.com/verdict/build/another-language) explains the same contract and has a small client in Python; this client is the reference implementation.

## Error handling

| Outcome             | Class                 | Notes                                                                                                     |
| ------------------- | --------------------- | --------------------------------------------------------------------------------------------------------- |
| Exit 0              | returns `Envelope<T>` | `schema_version` must be `"1"`                                                                            |
| Exit 1 (refusal)    | `VerdictRefusalError` | `code`, `message`, `hint`, `warnings`, `body`, `problems`, `problems_truncated`, `candidates`, `retry_at` |
| Exit 1 (gate/check) | `VerdictGateError`    | `envelope` carries the failing `data` and `warnings`                                                      |
| Exit 2 (usage)      | `VerdictUsageError`   | an argv mistake: no envelope; `stderr` carries usage                                                      |
| Exit 2 (no target)  | `VerdictRefusalError` | `code` is `target-unresolved`: a pair verb with no resolvable target, carried as an envelope              |
| Exit 3 / crash      | `VerdictProcessError` | `exitCode`, `signal`, `stdout`, `stderr`                                                                  |
| Timeout             | `VerdictTimeoutError` | extends `VerdictProcessError`; the child is killed                                                        |
| Missing binary      | `VerdictSpawnError`   | `repair` is the reinstall command                                                                         |
| Wrong envelope      | `VerdictSchemaError`  | version drift fails loud, never misreads                                                                  |

`VerdictGateError` covers the success-shaped exit 1 a `gate` run
returns when the verdict is no; read `error.envelope.data` for the failing
dimensions. `VerdictRefusal` and `VerdictCrash` are aliases for
`VerdictRefusalError` and `VerdictProcessError`. `RefusalCode` is the generated union of exact
refusal codes (open to future codes); prefix families (`missing-*`,
`bad-*`) accept any suffix.

## Options

```ts
createClient({
  bin: "/custom/verdict", // default: resolved per VERDICT_BIN → package → PATH
  cwd: "path/to/repo", // default: process.cwd()
  env: { REVIEW_BUDGET_USD: "5" }, // merged over process.env
  timeoutMs: 60_000, // default: 300_000; the child is killed past it
  stderr: "pipe", // default: "inherit" (human progress stays on stderr)
  maxStdoutBytes: 8 * 1024 * 1024, // stdout bound; over it the child dies
});
```

## Runnable examples

The mutating verbs have runnable examples in
[`examples/typescript-client/`](../../examples/typescript-client): `record`
(including `--dry-run`), `post --dry-run`, and `config` validation, each run
end to end against the built binary, a bundle the real `fetch-local` producer
wrote, and a network-dead `gh` stub on `PATH`.

```sh
make build && make clients-ts
node examples/typescript-client/record.ts
```

`make clients-ts` executes all three through `test/examples.test.mjs` and
checks the `ok:` checkpoints they print, so a stale example fails this gate.

## Regenerating the generated sources

`src/types.gen.ts` (envelope `$defs`) and the platform → npm package map
(`src/platforms.gen.ts` for the client, `scripts/npm-shim/platforms.gen.json`
for the install shim) are rendered from `schemas/envelope.schema.json` and
`release/contract.json`:

```sh
node clients/ts/scripts/gen-ts-types.mjs          # rewrite
node clients/ts/scripts/gen-ts-types.mjs --check  # drift gate (CI)
```

`src/refusal-codes.gen.ts` is rendered from the refusal-code registry in
`internal/core/refusalcodes.go` — the same list the Go code refuses with, so a
code the binary can emit is never missing from the union:

```sh
go run ./cmd/tsgen -write  # rewrite (make tsgen)
go run ./cmd/tsgen         # drift gate (runs in make clients-ts)
```

`make clients-ts` runs both gates, builds the binary, then tests and
typechecks. The Node generator needs Node ≥ 18 and works on Bun; it has no
dependencies outside Node builtins.

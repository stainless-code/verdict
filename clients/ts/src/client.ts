import { spawn } from "node:child_process";
import { accessSync, constants } from "node:fs";
import { createRequire } from "node:module";
import { delimiter, join } from "node:path";
import {
  assertEnvelope,
  assertRefusalEnvelope,
  type DataFor,
  type Envelope,
} from "./envelope.js";
import {
  VERDICT_REPAIR,
  VerdictGateError,
  VerdictProcessError,
  VerdictRefusalError,
  VerdictSchemaError,
  VerdictSpawnError,
  VerdictTimeoutError,
  VerdictUsageError,
} from "./errors.js";
import { PLATFORM_PACKAGES } from "./platforms.gen.js";
import { stopProcess } from "./stop.js";

export const DEFAULT_TIMEOUT_MS = 300_000;

export const DEFAULT_MAX_STDOUT = 8 * 1024 * 1024;

export interface RunOptions {
  cwd?: string;
  env?: NodeJS.ProcessEnv;
  timeoutMs?: number;
  stderr?: "inherit" | "pipe";
  maxStdoutBytes?: number;
  /**
   * Aborting sends SIGINT, what Ctrl-C sends, so verdict stops its agent and
   * exits 3. Windows has no SIGINT to deliver: there verdict's whole process
   * tree is ended.
   */
  signal?: AbortSignal;
  /** Called with each stderr chunk as it arrives; implies `stderr: "pipe"`. */
  onStderr?: (chunk: string) => void;
}

type SpawnOptions = Required<
  Omit<RunOptions, "cwd" | "env" | "signal" | "onStderr">
> &
  Pick<RunOptions, "cwd" | "env" | "signal" | "onStderr">;

export interface ClientOptions extends RunOptions {
  bin?: string;
}

export function resolveBin(explicit?: string): string {
  if (explicit) return explicit;
  const fromEnv = process.env["VERDICT_BIN"];
  if (fromEnv) return fromEnv;
  const key = `${process.platform}-${process.arch}`;
  const pkg = PLATFORM_PACKAGES[key];
  if (pkg !== undefined) {
    // Resolve from this module, as the wrapper's shim does: the platform
    // package installs beside the wrapper or in its own node_modules.
    const require = createRequire(import.meta.url);
    for (const sub of [`${pkg}/bin/verdict`, `${pkg}/bin/verdict.exe`]) {
      try {
        return require.resolve(sub);
      } catch {}
    }
  }
  const found = findOnPath();
  if (found) return found;
  throw new VerdictSpawnError(
    fromEnv || "verdict",
    `no binary for ${key} and none on PATH (repair: ${VERDICT_REPAIR})`,
  );
}

function findOnPath(): string | undefined {
  const names =
    process.platform === "win32" ? ["verdict.exe", "verdict"] : ["verdict"];
  const dirs = (process.env["PATH"] ?? "").split(delimiter);
  for (const dir of dirs) {
    if (!dir) continue;
    for (const name of names) {
      const candidate = join(dir, name);
      try {
        accessSync(candidate, constants.X_OK);
        return candidate;
      } catch {}
    }
  }
  return undefined;
}

interface ChildResult {
  code: number | null;
  signal: string | null;
  stdout: string;
  stderr: string;
  spawnCause?: string;
}

function spawnOnce(
  bin: string,
  argv: string[],
  opts: SpawnOptions,
): Promise<ChildResult> {
  return new Promise((resolve) => {
    const stderrMode =
      opts.stderr === "pipe" || opts.onStderr !== undefined
        ? "pipe"
        : "inherit";
    if (opts.signal?.aborted) {
      resolve({
        code: null,
        signal: "SIGINT",
        stdout: "",
        stderr: "",
      });
      return;
    }
    const child = spawn(bin, argv, {
      cwd: opts.cwd,
      env:
        opts.env === undefined ? process.env : { ...process.env, ...opts.env },
      stdio: ["ignore", "pipe", stderrMode],
      shell: false,
      windowsHide: true,
    });
    let stdout = Buffer.alloc(0);
    let stderr = Buffer.alloc(0);
    let settled = false;
    const interrupt = (): void => stopProcess(child, "SIGINT");
    opts.signal?.addEventListener("abort", interrupt, { once: true });
    const finish = (result: ChildResult): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      opts.signal?.removeEventListener("abort", interrupt);
      resolve(result);
    };
    const timer = setTimeout(() => {
      const partial = stdout.toString("utf8");
      const partialErr = stderr.toString("utf8");
      try {
        stopProcess(child, "SIGKILL");
      } catch {}
      finish({
        code: null,
        signal: "SIGKILL",
        stdout: partial,
        stderr: partialErr,
        spawnCause: `timeout:${opts.timeoutMs}`,
      });
    }, opts.timeoutMs);
    timer.unref?.();
    child.on("error", (cause: unknown) => {
      const message = cause instanceof Error ? cause.message : String(cause);
      finish({
        code: null,
        signal: null,
        stdout: stdout.toString("utf8"),
        stderr: stderr.toString("utf8"),
        spawnCause: message,
      });
    });
    child.stdout?.on("data", (chunk: Buffer) => {
      stdout = Buffer.concat([stdout, chunk]);
      // Output keeps arriving until the kill lands; stop the child once.
      if (!settled && stdout.length > opts.maxStdoutBytes) {
        try {
          stopProcess(child, "SIGKILL");
        } catch {}
        finish({
          code: null,
          signal: "SIGKILL",
          stdout: stdout.toString("utf8", 0, opts.maxStdoutBytes),
          stderr: stderr.toString("utf8"),
          spawnCause: `stdout-cap:${opts.maxStdoutBytes}`,
        });
      }
    });
    if (stderrMode === "pipe") {
      child.stderr?.on("data", (chunk: Buffer) => {
        stderr = Buffer.concat([stderr, chunk]);
        opts.onStderr?.(chunk.toString("utf8"));
      });
    }
    child.on("close", (code, signal) => {
      finish({
        code,
        signal,
        stdout: stdout.toString("utf8"),
        stderr: stderr.toString("utf8"),
      });
    });
  });
}

function parseSingleEnvelope(stdout: string): unknown {
  const trimmed = stdout.trim();
  if (!trimmed) {
    throw new VerdictProcessError("verdict printed no stdout envelope", {
      stdout,
    });
  }
  try {
    return JSON.parse(trimmed);
  } catch (cause) {
    const detail = cause instanceof Error ? cause.message : String(cause);
    throw new VerdictProcessError(
      `verdict stdout is not exactly one JSON envelope: ${detail}`,
      { stdout },
    );
  }
}

// Exit 1 with `error: null` and an object `data` is a gate/check verdict of no,
// not a refusal. `data: null` stays on the refusal path, where the missing
// error body is a schema error rather than a gate failure.
function isGateEnvelope(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return false;
  }
  const record = value as Record<string, unknown>;
  const data = record["data"];
  return (
    record["error"] === null &&
    typeof data === "object" &&
    data !== null &&
    !Array.isArray(data)
  );
}

/** The refusal envelope on stdout, or undefined when stdout holds none. */
function tryRefusalEnvelope(stdout: string) {
  if (stdout.trim() === "") return undefined;
  try {
    const parsed = parseSingleEnvelope(stdout);
    assertRefusalEnvelope(parsed, stdout);
    return parsed;
  } catch {
    return undefined;
  }
}

function throwForExit<T>(
  verb: string,
  result: ChildResult,
  stdout: string,
): Envelope<T> {
  if (result.spawnCause !== undefined) {
    if (result.spawnCause.startsWith("timeout:")) {
      const timeoutMs = Number(result.spawnCause.slice("timeout:".length));
      throw new VerdictTimeoutError(timeoutMs, {
        stdout: result.stdout,
        stderr: result.stderr,
      });
    }
    if (result.spawnCause.startsWith("stdout-cap:")) {
      throw new VerdictProcessError(
        `verdict stdout exceeded the ${result.spawnCause.slice("stdout-cap:".length)}-byte cap`,
        { stdout: result.stdout, stderr: result.stderr },
      );
    }
    throw new VerdictProcessError(
      `verdict ${verb} could not spawn: ${result.spawnCause}`,
      { stdout: result.stdout, stderr: result.stderr },
    );
  }
  if (result.code === 0) {
    const parsed = parseSingleEnvelope(stdout);
    assertEnvelope<T>(parsed, stdout);
    return parsed;
  }
  if (result.code === 1) {
    const parsed = parseSingleEnvelope(stdout);
    // Exit 1 has two shapes: a refusal (`data` null plus an `error` body) and a
    // gate verdict that is simply no (`error` null plus a `data` object). The
    // gate shape is still validated, so a malformed exit-1 envelope fails loud
    // instead of arriving as a typed envelope nobody checked.
    if (isGateEnvelope(parsed)) {
      assertEnvelope<T>(parsed, stdout);
      if (verb === "pr-wait") return parsed;
      throw new VerdictGateError(parsed);
    }
    assertRefusalEnvelope(parsed, stdout);
    throw new VerdictRefusalError(
      parsed.error.code,
      parsed.error.message,
      parsed.warnings,
      parsed.error,
    );
  }
  if (result.code === 2) {
    // Exit 2 is the usage class. An argv mistake prints no envelope, but a
    // pair verb with no resolvable target exits 2 with a typed refusal
    // envelope (`target-unresolved`) under --json: surface that code.
    const refusal = tryRefusalEnvelope(stdout);
    if (refusal !== undefined) {
      throw new VerdictRefusalError(
        refusal.error.code,
        refusal.error.message,
        refusal.warnings,
        refusal.error,
      );
    }
    throw new VerdictUsageError(
      result.stderr || `verdict ${verb}: usage error`,
    );
  }
  throw new VerdictProcessError(
    `verdict ${verb} failed: exit ${result.code ?? "?"}${result.signal ? ` (${result.signal})` : ""}`,
    {
      exitCode: result.code,
      signal: result.signal,
      stdout: result.stdout,
      stderr: result.stderr,
    },
  );
}

export interface VerdictClient {
  readonly bin: string;
  run<T = unknown>(
    verb: string,
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<T>>;
  report(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["report"]>>;
  /**
   * The only gating verb: `--max-severity` (and `--category` with a tier),
   * `--require-head`, and `--max-risk`, with `--live` and `--coverage` as
   * postures. A failed gate throws {@link VerdictGateError}; `report` is the
   * advisory read and never does.
   */
  gate(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["gate"]>>;
  post(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["post"]>>;
  record(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["record"]>>;
  next(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["next"]>>;
  show(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["show"]>>;
  prWait(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["pr-wait"]>>;
  ready(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["ready"]>>;
  triage(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["triage"]>>;
  fetch(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["fetch"]>>;
  fetchLocal(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["fetch-local"]>>;
  threads(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["threads"]>>;
  verify(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["verify"]>>;
  checkTree(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["check-tree"]>>;
  config(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["config"]>>;
  doctor(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["doctor"]>>;
  calibrate(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["calibrate"]>>;
  trend(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["trend"]>>;
  risk(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["risk"]>>;
  handoff(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["handoff"]>>;
  index(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["index"]>>;
  journal(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["journal"]>>;
  adopt(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["adopt"]>>;
  ingest(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["ingest"]>>;
  fix(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["fix"]>>;
  learn(
    args?: string[],
    opts?: RunOptions,
  ): Promise<Envelope<DataFor["learn"]>>;
  pack(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["pack"]>>;
  init(args?: string[], opts?: RunOptions): Promise<Envelope<DataFor["init"]>>;
}

export function createClient(defaults: ClientOptions = {}): VerdictClient {
  async function run<T = unknown>(
    verb: string,
    args: string[] = [],
    opts: RunOptions = {},
  ): Promise<Envelope<T>> {
    const merged: SpawnOptions = {
      timeoutMs: opts.timeoutMs ?? defaults.timeoutMs ?? DEFAULT_TIMEOUT_MS,
      stderr: opts.stderr ?? defaults.stderr ?? "inherit",
      maxStdoutBytes:
        opts.maxStdoutBytes ?? defaults.maxStdoutBytes ?? DEFAULT_MAX_STDOUT,
      cwd: opts.cwd ?? defaults.cwd,
      env: opts.env ?? defaults.env,
      signal: opts.signal ?? defaults.signal,
      onStderr: opts.onStderr ?? defaults.onStderr,
    };
    const bin = defaults.bin ?? resolveBin();
    const argv =
      args.includes("--json") || args.includes("--json=true")
        ? [verb, ...args]
        : [verb, ...args, "--json"];
    const result = await spawnOnce(bin, argv, merged);
    if (
      result.spawnCause !== undefined &&
      !result.spawnCause.startsWith("timeout:") &&
      !result.spawnCause.startsWith("stdout-cap:")
    ) {
      throw new VerdictSpawnError(bin, result.spawnCause);
    }
    return throwForExit<T>(verb, result, result.stdout);
  }

  const client: VerdictClient = {
    get bin() {
      return defaults.bin ?? resolveBin();
    },
    run,
    report: (args, opts) => run<DataFor["report"]>("report", args, opts),
    gate: (args, opts) => run<DataFor["gate"]>("gate", args, opts),
    post: (args, opts) => run<DataFor["post"]>("post", args, opts),
    record: (args, opts) => run<DataFor["record"]>("record", args, opts),
    next: (args, opts) => run<DataFor["next"]>("next", args, opts),
    show: (args, opts) => run<DataFor["show"]>("show", args, opts),
    prWait: (args, opts) => run<DataFor["pr-wait"]>("pr-wait", args, opts),
    ready: (args, opts) => run<DataFor["ready"]>("ready", args, opts),
    triage: (args, opts) => run<DataFor["triage"]>("triage", args, opts),
    fetch: (args, opts) => run<DataFor["fetch"]>("fetch", args, opts),
    fetchLocal: (args, opts) =>
      run<DataFor["fetch-local"]>("fetch-local", args, opts),
    threads: (args, opts) => run<DataFor["threads"]>("threads", args, opts),
    verify: (args, opts) => run<DataFor["verify"]>("verify", args, opts),
    checkTree: (args, opts) =>
      run<DataFor["check-tree"]>("check-tree", args, opts),
    config: (args, opts) => run<DataFor["config"]>("config", args, opts),
    doctor: (args, opts) => run<DataFor["doctor"]>("doctor", args, opts),
    calibrate: (args, opts) =>
      run<DataFor["calibrate"]>("calibrate", args, opts),
    trend: (args, opts) => run<DataFor["trend"]>("trend", args, opts),
    risk: (args, opts) => run<DataFor["risk"]>("risk", args, opts),
    handoff: (args, opts) => run<DataFor["handoff"]>("handoff", args, opts),
    index: (args, opts) => run<DataFor["index"]>("index", args, opts),
    journal: (args, opts) => run<DataFor["journal"]>("journal", args, opts),
    adopt: (args, opts) => run<DataFor["adopt"]>("adopt", args, opts),
    ingest: (args, opts) => run<DataFor["ingest"]>("ingest", args, opts),
    fix: (args, opts) => run<DataFor["fix"]>("fix", args, opts),
    learn: (args, opts) => run<DataFor["learn"]>("learn", args, opts),
    pack: (args, opts) => run<DataFor["pack"]>("pack", args, opts),
    init: (args, opts) => run<DataFor["init"]>("init", args, opts),
  };
  return client;
}

export function run<T = unknown>(
  verb: string,
  args: string[] = [],
  opts: ClientOptions = {},
): Promise<Envelope<T>> {
  return createClient(opts).run<T>(verb, args);
}

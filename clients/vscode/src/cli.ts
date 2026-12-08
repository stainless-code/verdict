import * as vscode from "vscode";
import { createClient, type VerdictClient } from "../../ts/src/client.js";
import type { Envelope } from "../../ts/src/envelope.js";
import { VerdictGateError, VerdictRefusalError } from "../../ts/src/errors.js";
import type { ServeRow } from "../../ts/src/types.gen.js";

// A review launches agents for as long as verdict's own --timeout allows, so
// the client's bound only catches a process that is truly stuck.
const TIMEOUT_MS = 2 * 60 * 60 * 1000;

export function client(
  bin: string,
  folder: vscode.WorkspaceFolder,
): VerdictClient {
  return createClient({
    bin,
    cwd: folder.uri.fsPath,
    stderr: "pipe",
    timeoutMs: TIMEOUT_MS,
    maxStdoutBytes: 64 * 1024 * 1024,
  });
}

// A bundle whose files name no repository leaves its row's `repo` empty;
// verdict then infers it from the checkout, as `trend` reports.
export async function repositoryOf(
  verdict: VerdictClient,
  row: ServeRow,
): Promise<string> {
  return row.repo || (await verdict.trend()).repo;
}

/** A gate or check that answered no is still an answer. */
export async function verdictOf<T>(
  call: Promise<Envelope<T>>,
): Promise<Envelope<T>> {
  try {
    return await call;
  } catch (error) {
    if (error instanceof VerdictGateError) {
      return error.envelope as Envelope<T>;
    }
    throw error;
  }
}

/** What went wrong, in verdict's own words, with its hint. */
export function explain(error: unknown): string {
  if (error instanceof VerdictRefusalError) {
    const hint = error.hint ? ` — ${error.hint}` : "";
    return `${error.code}: ${error.message}${hint}`;
  }
  return error instanceof Error ? error.message : String(error);
}

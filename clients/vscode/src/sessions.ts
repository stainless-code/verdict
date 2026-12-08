// One `verdict lsp` per workspace folder. Diagnostics, hover and code actions
// come from the server; this file only starts it and carries commands to it.
import * as vscode from "vscode";
import {
  CloseAction,
  ErrorAction,
  ExecuteCommandRequest,
  LanguageClient,
  type LanguageClientOptions,
  type ServerOptions,
} from "vscode-languageclient/node";
import type { Envelope } from "../../ts/src/envelope.js";
import type { LspData, ServeRow } from "../../ts/src/types.gen.js";
import { findVerdict } from "./binary.js";
import { canWrite, config } from "./config.js";

/** The internal command a server code action is rewritten to. */
export const CODE_ACTION = "verdict.internal.codeAction";

// What a server code action may name; each runs through the extension.
const ROUTED_COMMANDS = [
  "verdict.accept",
  "verdict.dismiss",
  "verdict.verify",
  "verdict.applyPatch",
  "verdict.packTest",
];

export interface Session {
  folder: vscode.WorkspaceFolder;
  bin: string;
  args: string[];
  client: LanguageClient;
}

export interface Bundles {
  rows: ServeRow[];
  /** The bundle the server publishes diagnostics for. */
  published: ServeRow | undefined;
}

// The base client registers each advertised command id as a VS Code command,
// which two folders' servers would register twice.
class VerdictLanguageClient extends LanguageClient {
  override registerFeature(
    feature: Parameters<LanguageClient["registerFeature"]>[0],
  ): void {
    const registered = feature as { registrationType?: { method?: string } };
    if (registered.registrationType?.method === "workspace/executeCommand") {
      return;
    }
    super.registerFeature(feature);
  }
}

export class Sessions implements vscode.Disposable {
  private active: Session[] = [];
  private pending: Promise<void> = Promise.resolve();
  private disposed = false;
  private readonly changed = new vscode.EventEmitter<void>();
  readonly onDidChange = this.changed.event;
  /** Why the last start ran no server, for the views and the tests. */
  problem = "";

  constructor(private readonly output: vscode.LogOutputChannel) {}

  list(): readonly Session[] {
    return this.active;
  }

  /** Stops every server and starts them again from the current settings. */
  restart(): Promise<void> {
    this.pending = this.pending.then(async () => {
      if (this.disposed) return;
      try {
        await this.stop();
        await this.start();
      } catch (error) {
        // One failed start must not stop every later one.
        this.report(String(error));
      }
      this.changed.fire();
    });
    return this.pending;
  }

  /** The folder the active editor is in, else the first one served. */
  current(): Session | undefined {
    const uri = vscode.window.activeTextEditor?.document.uri;
    const folder = uri && vscode.workspace.getWorkspaceFolder(uri);
    return (
      this.active.find(
        (s) => s.folder.uri.toString() === folder?.uri.toString(),
      ) ?? this.active[0]
    );
  }

  byFolder(uri: string): Session | undefined {
    return this.active.find((s) => s.folder.uri.toString() === uri);
  }

  async execute(
    session: Session,
    command: string,
    args: unknown[] = [],
    token?: vscode.CancellationToken,
  ): Promise<Envelope<LspData>> {
    return (await session.client.sendRequest(
      ExecuteCommandRequest.type,
      { command, arguments: args },
      token,
    )) as Envelope<LspData>;
  }

  async bundles(session: Session): Promise<Bundles> {
    const { data } = await this.execute(session, "verdict.bundles");
    const rows = data.rows ?? [];
    const selected = data.selected?.[0];
    return {
      rows,
      published: rows.find(
        (r) => r.root === selected?.root && r.bundle === selected?.bundle,
      ),
    };
  }

  dispose(): void {
    void this.shutdown();
    this.changed.dispose();
  }

  /** Stops every server for good, including one a restart is still starting. */
  async shutdown(): Promise<void> {
    this.disposed = true;
    await Promise.all([this.stop(), this.pending]);
  }

  async stop(): Promise<void> {
    const stopping = this.active;
    this.active = [];
    await Promise.allSettled(stopping.map((s) => s.client.dispose()));
  }

  private async start(): Promise<void> {
    if (this.disposed) return;
    this.problem = "";
    const folders = (vscode.workspace.workspaceFolders ?? []).filter(
      (f) => f.uri.scheme === "file",
    );
    if (folders.length === 0) return;
    const found = findVerdict({
      setting: config.path(),
      env: process.env,
      workspaceFolders: folders.map((f) => f.uri.fsPath),
      trusted: vscode.workspace.isTrusted,
      useWorkspaceInstall: config.useWorkspaceInstall(),
      platform: process.platform,
      arch: process.arch,
    });
    if ("problem" in found) {
      this.report(found.problem);
      return;
    }
    this.output.info(`using ${found.bin} (${found.source})`);
    for (const folder of folders) {
      if (this.disposed) return;
      await this.serve(folder, found.bin);
    }
  }

  private async serve(
    folder: vscode.WorkspaceFolder,
    bin: string,
  ): Promise<void> {
    const args = ["lsp", "--root", folder.uri.fsPath];
    if (!canWrite()) args.push("--read-only");
    const client = new VerdictLanguageClient(
      "verdict",
      `Verdict (${folder.name})`,
      this.server(bin, args, folder),
      this.options(folder),
    );
    try {
      await client.start();
    } catch (error) {
      // A folder outside any git checkout has no bundles to serve.
      this.output.warn(`${folder.name}: ${String(error)}`);
      await client.dispose().catch(() => undefined);
      return;
    }
    if (this.disposed) {
      await client.dispose().catch(() => undefined);
      return;
    }
    const advertised =
      client.initializeResult?.capabilities.executeCommandProvider?.commands ??
      [];
    if (!advertised.includes("verdict.findings")) {
      const version = client.initializeResult?.serverInfo?.version ?? "unknown";
      this.report(
        `verdict ${version} is too old for this extension: update it ` +
          "(npm i -g @stainless-code/verdict@latest)",
      );
      await client.dispose().catch(() => undefined);
      return;
    }
    this.active.push({ folder, bin, args, client });
  }

  private server(
    bin: string,
    args: string[],
    folder: vscode.WorkspaceFolder,
  ): ServerOptions {
    return { command: bin, args, options: { cwd: folder.uri.fsPath } };
  }

  private options(folder: vscode.WorkspaceFolder): LanguageClientOptions {
    const literal = folder.uri.fsPath.replace(/[*?{}[\]]/g, "[$&]");
    let crashes = 0;
    return {
      documentSelector: [{ scheme: "file", pattern: `${literal}/**` }],
      workspaceFolder: folder,
      outputChannel: this.output,
      initializationFailedHandler: () => false,
      errorHandler: {
        error: () => ({ action: ErrorAction.Continue, handled: true }),
        closed: () => ({
          action:
            ++crashes <= 3 ? CloseAction.Restart : CloseAction.DoNotRestart,
          handled: true,
        }),
      },
      middleware: {
        provideCodeActions: async (document, range, context, token, next) => {
          const actions = await next(document, range, context, token);
          return actions?.map((action) => rewrite(folder, action));
        },
      },
    };
  }

  private report(problem: string): void {
    this.problem = problem;
    this.output.error(problem);
    void vscode.window.showErrorMessage(`Verdict: ${problem}`);
  }
}

function rewrite(
  folder: vscode.WorkspaceFolder,
  action: vscode.Command | vscode.CodeAction,
): vscode.Command | vscode.CodeAction {
  const command = action instanceof vscode.CodeAction ? action.command : action;
  if (!command || !ROUTED_COMMANDS.includes(command.command)) return action;
  const routed: vscode.Command = {
    title: command.title,
    command: CODE_ACTION,
    arguments: [
      folder.uri.toString(),
      command.command,
      command.arguments ?? [],
    ],
  };
  if (!(action instanceof vscode.CodeAction)) return routed;
  action.command = routed;
  return action;
}

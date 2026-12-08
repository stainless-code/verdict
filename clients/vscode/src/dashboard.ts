// `verdict serve` in a webview. The start URL carries the session token: it
// goes into the frame and nowhere else, never a log or stored state, and the
// server stops when the panel closes.
import { spawn, type ChildProcess } from "node:child_process";
import { randomBytes } from "node:crypto";
import * as vscode from "vscode";
import { stopProcess } from "../../ts/src/stop.js";
import { canWrite } from "./config.js";
import type { Sessions } from "./sessions.js";

const START_TIMEOUT_MS = 60_000;

interface Running {
  panel: vscode.WebviewPanel;
  server: ChildProcess;
  port: number;
}

export class Dashboard implements vscode.Disposable {
  private running: Running | undefined;
  private opening: Promise<void> | undefined;
  /** The server not yet shown in a panel. */
  private starting: ChildProcess | undefined;
  private disposed = false;

  constructor(
    private readonly sessions: Sessions,
    private readonly output: vscode.LogOutputChannel,
  ) {}

  port(): number | undefined {
    return this.running?.port;
  }

  open(): Promise<void> {
    if (this.disposed) return Promise.resolve();
    if (this.running) {
      this.running.panel.reveal();
      return Promise.resolve();
    }
    if (this.opening) return this.opening;
    const opening = this.start().finally(() => {
      if (this.opening === opening) this.opening = undefined;
    });
    this.opening = opening;
    return opening;
  }

  /** Also cancels an opening, whose server would keep the old posture. */
  close(): void {
    const starting = this.starting;
    this.starting = undefined;
    this.opening = undefined;
    if (starting) stopProcess(starting, "SIGINT");
    this.running?.panel.dispose();
  }

  dispose(): void {
    this.disposed = true;
    this.close();
  }

  private async start(): Promise<void> {
    const session = this.sessions.current();
    if (!session) {
      void vscode.window.showErrorMessage(
        `Verdict: ${this.sessions.problem || "open a folder inside a git checkout"}`,
      );
      return;
    }
    const args = ["serve", "--embed-vscode", "--json"];
    if (!canWrite()) args.push("--read-only");
    const server = spawn(session.bin, args, {
      cwd: session.folder.uri.fsPath,
      stdio: ["ignore", "pipe", "pipe"],
      windowsHide: true,
    });
    server.stderr?.on("data", (chunk: Buffer) => {
      this.output.info(redact(chunk.toString("utf8").trimEnd()));
    });
    this.starting = server;
    let url: URL;
    try {
      url = await startURL(server);
    } catch (error) {
      if (this.starting !== server) return;
      this.starting = undefined;
      stopProcess(server, "SIGINT");
      void vscode.window.showErrorMessage(
        `Verdict: ${redact(error instanceof Error ? error.message : String(error))}`,
      );
      return;
    }
    // Closed while starting: close() has already stopped this server.
    if (this.starting !== server) return;
    this.starting = undefined;
    const panel = vscode.window.createWebviewPanel(
      "verdict.dashboard",
      "Verdict Dashboard",
      vscode.ViewColumn.Active,
      // Scripts for the framed app: the outer page's policy allows none.
      { enableScripts: true, localResourceRoots: [] },
    );
    panel.webview.html = page(url);
    this.running = { panel, server, port: Number(url.port) };
    panel.onDidDispose(() => {
      this.running = undefined;
      stopProcess(server, "SIGINT");
    });
    server.once("exit", () => {
      if (this.running?.server === server) panel.dispose();
    });
  }
}

/** The URL `serve --json` announces, refused unless it is loopback. */
function startURL(server: ChildProcess): Promise<URL> {
  return new Promise((resolve, reject) => {
    let stdout = "";
    const timer = setTimeout(
      () => reject(new Error("verdict serve did not start in time")),
      START_TIMEOUT_MS,
    );
    const settle = (outcome: () => void): void => {
      clearTimeout(timer);
      outcome();
    };
    server.once("error", (error) => settle(() => reject(error)));
    server.once("exit", (code) =>
      settle(() => reject(new Error(refusal(stdout, code)))),
    );
    server.stdout?.on("data", (chunk: Buffer) => {
      stdout += chunk.toString("utf8");
      const envelope = parse(stdout);
      const announced = envelope?.data?.url;
      if (!announced) return;
      const url = new URL(announced);
      if (url.protocol !== "http:" || url.hostname !== "127.0.0.1") {
        settle(() =>
          reject(new Error("verdict serve announced a URL off loopback")),
        );
        return;
      }
      settle(() => resolve(url));
    });
  });
}

function parse(
  stdout: string,
): { data?: { url?: string }; error?: { message?: string } } | undefined {
  try {
    return JSON.parse(stdout);
  } catch {
    return undefined;
  }
}

function refusal(stdout: string, code: number | null): string {
  return (
    parse(stdout)?.error?.message ??
    `verdict serve exited ${code} (an older verdict has no --embed-vscode)`
  );
}

function redact(text: string): string {
  return text.replace(/token=[^&\s"]+/g, "token=…");
}

function page(url: URL): string {
  const nonce = randomBytes(16).toString("base64");
  const src = url.href.replace(/&/g, "&amp;").replace(/"/g, "&quot;");
  return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; frame-src ${url.origin}; style-src 'nonce-${nonce}'">
<style nonce="${nonce}">html,body{margin:0;padding:0;height:100%}iframe{border:0;width:100%;height:100vh;display:block}</style>
<title>Verdict Dashboard</title>
</head>
<body>
<iframe title="Verdict Dashboard" sandbox="allow-scripts allow-same-origin allow-forms" src="${src}"></iframe>
</body>
</html>`;
}

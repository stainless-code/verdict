// The editor surface of verdict. Everything it knows comes from `verdict lsp`,
// the CLI's --json envelopes and `verdict serve`; it holds no review logic,
// reads no credential and opens no connection of its own.
import * as vscode from "vscode";
import type { DoctorData } from "../../ts/src/types.gen.js";
import { client, explain, verdictOf } from "./cli.js";
import { canWrite } from "./config.js";
import { Dashboard } from "./dashboard.js";
import {
  FindingsTree,
  openLocation,
  type Filter,
  type FindingNode,
} from "./findings.js";
import { Reviewer } from "./review.js";
import { CODE_ACTION, Sessions, type Session } from "./sessions.js";
import { StatusBar } from "./status.js";
import {
  fetchThreads,
  resolveThread,
  ThreadsTree,
  type ThreadNode,
} from "./threads.js";

/** What the end-to-end tests drive. Returned in test mode only. */
export interface Api {
  sessions: Sessions;
  findings: FindingsTree;
  threads: ThreadsTree;
  status: StatusBar;
  dashboard: Dashboard;
}

export async function activate(
  context: vscode.ExtensionContext,
): Promise<Api | undefined> {
  const output = vscode.window.createOutputChannel("Verdict", { log: true });
  const sessions = new Sessions(output);
  running = sessions;
  const findings = new FindingsTree(sessions, context.workspaceState);
  const threads = new ThreadsTree(sessions);
  const status = new StatusBar(sessions);
  const dashboard = new Dashboard(sessions, output);
  const findingsView = vscode.window.createTreeView("verdict.findingsView", {
    treeDataProvider: findings,
    showCollapseAll: true,
  });
  const threadsView = vscode.window.createTreeView("verdict.threadsView", {
    treeDataProvider: threads,
  });

  let timer: NodeJS.Timeout | undefined;
  const refresh = (): void => {
    clearTimeout(timer);
    timer = setTimeout(() => {
      findingsView.description = findings.describeFilter();
      findings.refresh();
      threads.refresh();
      void status.refresh();
    }, 250);
  };
  const reviewer = new Reviewer(sessions, output, refresh);

  const restart = async (): Promise<void> => {
    await vscode.commands.executeCommand(
      "setContext",
      "verdict.canWrite",
      canWrite(),
    );
    // A running dashboard keeps the posture it started with.
    dashboard.close();
    await sessions.restart();
  };

  // The stores change under the editor: a review in a terminal, a triage.
  const watchers: vscode.FileSystemWatcher[] = [];
  const watch = (): void => {
    for (const watcher of watchers.splice(0)) watcher.dispose();
    for (const folder of vscode.workspace.workspaceFolders ?? []) {
      const watcher = vscode.workspace.createFileSystemWatcher(
        new vscode.RelativePattern(folder, ".verdict/state/*/*.json"),
      );
      watcher.onDidCreate(refresh);
      watcher.onDidChange(refresh);
      watcher.onDidDelete(refresh);
      watchers.push(watcher);
    }
  };

  const write = async (
    session: Session,
    command: string,
    args: unknown[],
  ): Promise<void> => {
    if (!canWrite()) return;
    try {
      if (command === "verdict.verify") {
        await vscode.window.withProgress(
          {
            location: vscode.ProgressLocation.Notification,
            title: "Verdict: verifying in the sandbox",
            cancellable: true,
          },
          (_, token) => sessions.execute(session, command, args, token),
        );
      } else {
        await sessions.execute(session, command, args);
      }
    } catch (error) {
      // The server shows its own refusals; keep the detail in the log.
      output.warn(`${command}: ${explain(error)}`);
    }
    refresh();
  };

  const onFinding = async (
    command: string,
    node: FindingNode | undefined,
  ): Promise<void> => {
    if (!canWrite() || node?.kind !== "finding") return;
    const argument: Record<string, string> = {
      root: node.row.root,
      bundle: node.row.bundle,
      sig: node.entry.finding.sig,
    };
    if (command === "verdict.dismiss") {
      const rationale = await vscode.window.showInputBox({
        title: "Dismiss as false positive",
        prompt:
          "Why this finding is wrong. verdict stores it with the finding.",
        ignoreFocusOut: true,
      });
      if (!rationale) return;
      argument["rationale"] = rationale;
    }
    await write(node.session, command, [argument]);
  };

  const register = (
    id: string,
    run: (...args: never[]) => unknown,
  ): vscode.Disposable => vscode.commands.registerCommand(id, run);

  context.subscriptions.push(
    output,
    reviewer,
    sessions,
    status,
    dashboard,
    findingsView,
    threadsView,
    { dispose: () => watchers.forEach((w) => w.dispose()) },
    { dispose: () => clearTimeout(timer) },
    sessions.onDidChange(refresh),
    vscode.window.onDidChangeActiveTextEditor(() => void status.refresh()),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration("verdict")) void restart();
    }),
    vscode.workspace.onDidGrantWorkspaceTrust(() => void restart()),
    vscode.workspace.onDidChangeWorkspaceFolders(() => {
      watch();
      void restart();
    }),
    register("verdict.reviewStaged", () => reviewer.review("staged")),
    register("verdict.reviewBranch", () => reviewer.review("branch")),
    register("verdict.reviewPullRequest", () => reviewer.review("pr")),
    register("verdict.acceptFinding", (node: FindingNode) =>
      onFinding("verdict.accept", node),
    ),
    register("verdict.dismissFinding", (node: FindingNode) =>
      onFinding("verdict.dismiss", node),
    ),
    register("verdict.verifyFinding", (node: FindingNode) =>
      onFinding("verdict.verify", node),
    ),
    register(
      CODE_ACTION,
      async (folder: string, command: string, args: unknown[]) => {
        const session = sessions.byFolder(folder);
        if (session) await write(session, command, args);
      },
    ),
    register("verdict.fetchThreads", async (node?: ThreadNode) => {
      await fetchThreads(sessions, node);
      refresh();
    }),
    register("verdict.resolveThread", async (node: ThreadNode) => {
      await resolveThread(node);
      refresh();
    }),
    register("verdict.internal.open", openLocation),
    register("verdict.filterFindings", async () => {
      const filter = await pickFilter(findings.filter());
      if (filter) await findings.setFilter(filter);
      findingsView.description = findings.describeFilter();
    }),
    register("verdict.refreshViews", async () => {
      for (const session of sessions.list()) {
        await sessions
          .execute(session, "verdict.refresh")
          .catch((error: unknown) => output.warn(explain(error)));
      }
      refresh();
    }),
    register("verdict.showReadiness", () => status.showBreakdown()),
    register("verdict.openDashboard", () => dashboard.open()),
    register("verdict.doctor", () => doctor(sessions, output)),
    register("verdict.restart", restart),
  );

  watch();
  await restart();

  return context.extensionMode === vscode.ExtensionMode.Test
    ? { sessions, findings, threads, status, dashboard }
    : undefined;
}

let running: Sessions | undefined;

// Awaited, so each server gets its shutdown request.
export function deactivate(): Promise<void> | undefined {
  return running?.shutdown();
}

async function pickFilter(current: Filter): Promise<Filter | undefined> {
  const state = await vscode.window.showQuickPick(
    (["all", "open", "triaged"] as const).map((label) => ({
      label,
      picked: label === current.state,
    })),
    { title: "Show findings that are" },
  );
  if (!state) return undefined;
  const severity = await vscode.window.showQuickPick(
    ["critical", "important", "informational", "untagged"].map((label) => ({
      label,
      picked: current.severity.includes(label),
    })),
    { title: "With severity (none picked means any)", canPickMany: true },
  );
  if (!severity) return undefined;
  return { state: state.label, severity: severity.map((s) => s.label) };
}

async function doctor(
  sessions: Sessions,
  output: vscode.LogOutputChannel,
): Promise<string[]> {
  const session = sessions.current();
  if (!session) {
    void vscode.window.showErrorMessage(
      `Verdict: ${sessions.problem || "open a folder inside a git checkout"}`,
    );
    return [];
  }
  let lines: string[];
  try {
    const { data, next } = await verdictOf<DoctorData>(
      client(session.bin, session.folder).doctor(),
    );
    lines = [
      ...data.checks.map(
        (c) =>
          `${c.ok ? "ok" : c.severity.toUpperCase()} ${c.name} — ${c.detail}`,
      ),
      next,
    ];
  } catch (error) {
    lines = [explain(error)];
  }
  output.appendLine(["verdict doctor", ...lines].join("\n"));
  output.show(true);
  return lines;
}

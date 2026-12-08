// The unresolved review threads of every pull request bundle, from the feed
// verdict last fetched. Only `verdict threads` talks to the host.
import * as vscode from "vscode";
import type { LspThread, ServeRow } from "../../ts/src/types.gen.js";
import { client, explain, repositoryOf } from "./cli.js";
import { canWrite } from "./config.js";
import { openCommand } from "./findings.js";
import type { Session, Sessions } from "./sessions.js";

export type ThreadNode =
  | { kind: "bundle"; session: Session; row: ServeRow }
  | { kind: "thread"; session: Session; row: ServeRow; entry: LspThread }
  | { kind: "note"; text: string };

export class ThreadsTree implements vscode.TreeDataProvider<ThreadNode> {
  private readonly changed = new vscode.EventEmitter<void>();
  readonly onDidChangeTreeData = this.changed.event;

  constructor(private readonly sessions: Sessions) {}

  refresh(): void {
    this.changed.fire();
  }

  async getChildren(node?: ThreadNode): Promise<ThreadNode[]> {
    try {
      if (!node) return await pullRequests(this.sessions);
      if (node.kind !== "bundle") return [];
      return await this.threads(node);
    } catch (error) {
      return [{ kind: "note", text: explain(error) }];
    }
  }

  private async threads(
    node: Extract<ThreadNode, { kind: "bundle" }>,
  ): Promise<ThreadNode[]> {
    const { data } = await this.sessions.execute(
      node.session,
      "verdict.threads",
      [{ root: node.row.root, bundle: node.row.bundle }],
    );
    if (!data.fetched_at) {
      return [{ kind: "note", text: "Threads not fetched yet." }];
    }
    const threads = data.threads ?? [];
    if (threads.length === 0) {
      return [{ kind: "note", text: "No open threads." }];
    }
    const nodes: ThreadNode[] = threads.map((entry) => ({
      kind: "thread",
      session: node.session,
      row: node.row,
      entry,
    }));
    if (data.truncated) {
      nodes.push({ kind: "note", text: "The host feed was truncated." });
    }
    return nodes;
  }

  getTreeItem(node: ThreadNode): vscode.TreeItem {
    if (node.kind === "note") return new vscode.TreeItem(node.text);
    if (node.kind === "bundle") {
      const item = new vscode.TreeItem(
        pullRequest(node.row.repo, node.row),
        vscode.TreeItemCollapsibleState.Expanded,
      );
      item.iconPath = new vscode.ThemeIcon("git-pull-request");
      return item;
    }
    const { thread, uri, range } = node.entry;
    const body = String(thread.comments[0]?.["body"] ?? "");
    const item = new vscode.TreeItem(body.split("\n", 1)[0] || thread.path);
    const place =
      thread.line === null ? thread.path : `${thread.path}:${thread.line}`;
    item.description = `${thread.author} · ${place}${thread.outdated ? " · outdated" : ""}`;
    item.tooltip = thread.comments
      .map((c) => String(c["body"] ?? ""))
      .join("\n\n");
    item.iconPath = new vscode.ThemeIcon("comment-discussion");
    item.contextValue = "verdict.thread";
    item.command = openCommand(uri, range);
    return item;
  }
}

function pullRequest(repo: string, row: ServeRow): string {
  return repo ? `${repo} #${row.pr}` : `#${row.pr}`;
}

async function pullRequests(
  sessions: Sessions,
): Promise<Extract<ThreadNode, { kind: "bundle" }>[]> {
  const nodes: Extract<ThreadNode, { kind: "bundle" }>[] = [];
  for (const session of sessions.list()) {
    const { rows } = await sessions.bundles(session);
    for (const row of rows) {
      if (row.pr !== null) nodes.push({ kind: "bundle", session, row });
    }
  }
  return nodes;
}

export async function fetchThreads(
  sessions: Sessions,
  node?: ThreadNode,
): Promise<void> {
  if (!canWrite()) return;
  let target = node?.kind === "bundle" ? node : undefined;
  if (!target) {
    const all = await pullRequests(sessions);
    if (all.length <= 1) {
      target = all[0];
    } else {
      const pick = await vscode.window.showQuickPick(
        all.map((n) => ({ label: pullRequest(n.row.repo, n.row), n })),
        { placeHolder: "Fetch review threads for" },
      );
      if (!pick) return;
      target = pick.n;
    }
  }
  if (!target) {
    void vscode.window.showInformationMessage(
      "Verdict: no pull request bundle yet. Review a pull request first.",
    );
    return;
  }
  const { session, row } = target;
  const verdict = client(session.bin, session.folder);
  try {
    await verdict.threads([await repositoryOf(verdict, row), row.bundle]);
  } catch (error) {
    void vscode.window.showErrorMessage(`Verdict: ${explain(error)}`);
  }
}

export async function resolveThread(node: ThreadNode): Promise<void> {
  if (!canWrite() || node.kind !== "thread") return;
  const { session, row, entry } = node;
  const verdict = client(session.bin, session.folder);
  let repo: string;
  try {
    repo = await repositoryOf(verdict, row);
  } catch (error) {
    void vscode.window.showErrorMessage(`Verdict: ${explain(error)}`);
    return;
  }
  const confirmed = await vscode.window.showWarningMessage(
    `Resolve this thread on ${pullRequest(repo, row)}?`,
    {
      modal: true,
      detail: `${entry.thread.path}\nThis writes to the pull request host.`,
    },
    "Resolve",
  );
  if (confirmed !== "Resolve") return;
  try {
    const { data, warnings } = await verdict.run<{
      resolved: string[];
      skipped: { id: string; reason: string }[];
    }>("threads", ["resolve", repo, row.bundle, "--thread", entry.thread.id]);
    const skipped = data.skipped.find((s) => s.id === entry.thread.id);
    if (skipped) {
      void vscode.window.showWarningMessage(
        `Verdict: not resolved: ${skipped.reason}`,
      );
    }
    for (const warning of warnings) {
      void vscode.window.showWarningMessage(`Verdict: ${warning}`);
    }
    // The host changed; the stored feed is what the views read.
    await verdict.threads([row.repo, row.bundle]);
  } catch (error) {
    void vscode.window.showErrorMessage(`Verdict: ${explain(error)}`);
  }
}

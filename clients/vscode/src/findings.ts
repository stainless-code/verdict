// Bundle → file → finding, as verdict lists them. The filters are verdict's
// arguments: nothing is filtered, grouped or ordered here.
import * as vscode from "vscode";
import type {
  LspFile,
  LspFinding,
  LspRange,
  ServeRow,
} from "../../ts/src/types.gen.js";
import { explain } from "./cli.js";
import type { Session, Sessions } from "./sessions.js";

export interface Filter {
  state: "all" | "open" | "triaged";
  severity: string[];
}

export type FindingNode =
  | { kind: "bundle"; session: Session; row: ServeRow; published: boolean }
  | { kind: "file"; session: Session; row: ServeRow; file: LspFile }
  | {
      kind: "finding";
      session: Session;
      row: ServeRow;
      uri: string | null;
      entry: LspFinding;
    }
  | { kind: "note"; text: string };

const FILTER_KEY = "verdict.filter";

const ICONS: Record<string, vscode.ThemeIcon> = {
  critical: new vscode.ThemeIcon(
    "error",
    new vscode.ThemeColor("list.errorForeground"),
  ),
  important: new vscode.ThemeIcon(
    "warning",
    new vscode.ThemeColor("list.warningForeground"),
  ),
  informational: new vscode.ThemeIcon("info"),
};

export class FindingsTree implements vscode.TreeDataProvider<FindingNode> {
  private readonly changed = new vscode.EventEmitter<void>();
  readonly onDidChangeTreeData = this.changed.event;

  constructor(
    private readonly sessions: Sessions,
    private readonly memory: vscode.Memento,
  ) {}

  filter(): Filter {
    return this.memory.get<Filter>(FILTER_KEY, { state: "all", severity: [] });
  }

  async setFilter(filter: Filter): Promise<void> {
    await this.memory.update(FILTER_KEY, filter);
    this.refresh();
  }

  describeFilter(): string {
    const { state, severity } = this.filter();
    if (state === "all" && severity.length === 0) return "";
    return [state === "all" ? "" : state, severity.join(", ")]
      .filter(Boolean)
      .join(" · ");
  }

  refresh(): void {
    this.changed.fire();
  }

  async getChildren(node?: FindingNode): Promise<FindingNode[]> {
    try {
      if (!node) return await this.bundles();
      if (node.kind === "bundle") return await this.files(node);
      if (node.kind === "file") {
        return node.file.findings.map((entry) => ({
          kind: "finding",
          session: node.session,
          row: node.row,
          uri: node.file.uri,
          entry,
        }));
      }
      return [];
    } catch (error) {
      return [{ kind: "note", text: explain(error) }];
    }
  }

  private async bundles(): Promise<FindingNode[]> {
    const nodes: FindingNode[] = [];
    for (const session of this.sessions.list()) {
      const { rows, published } = await this.sessions.bundles(session);
      for (const row of rows) {
        nodes.push({
          kind: "bundle",
          session,
          row,
          published: row === published,
        });
      }
    }
    return nodes;
  }

  private async files(
    node: Extract<FindingNode, { kind: "bundle" }>,
  ): Promise<FindingNode[]> {
    const { state, severity } = this.filter();
    const argument = {
      root: node.row.root,
      bundle: node.row.bundle,
      state,
      ...(severity.length > 0 ? { severity } : {}),
    };
    const { data } = await this.sessions.execute(
      node.session,
      "verdict.findings",
      [argument],
    );
    const files = data.files ?? [];
    if (files.length === 0) {
      return [{ kind: "note", text: "No findings match the filter." }];
    }
    return files.map((file) => ({
      kind: "file",
      session: node.session,
      row: node.row,
      file,
    }));
  }

  getTreeItem(node: FindingNode): vscode.TreeItem {
    switch (node.kind) {
      case "bundle":
        return this.bundleItem(node);
      case "file": {
        const item = new vscode.TreeItem(
          node.file.path || "(no file)",
          vscode.TreeItemCollapsibleState.Expanded,
        );
        item.iconPath = vscode.ThemeIcon.File;
        if (node.file.uri) item.resourceUri = vscode.Uri.parse(node.file.uri);
        return item;
      }
      case "finding":
        return findingItem(node);
      case "note":
        return new vscode.TreeItem(node.text);
    }
  }

  private bundleItem(
    node: Extract<FindingNode, { kind: "bundle" }>,
  ): vscode.TreeItem {
    const several = this.sessions.list().length > 1;
    const label = several
      ? `${node.session.folder.name}: ${node.row.bundle}`
      : node.row.bundle;
    const item = new vscode.TreeItem(
      label,
      node.published
        ? vscode.TreeItemCollapsibleState.Expanded
        : vscode.TreeItemCollapsibleState.Collapsed,
    );
    item.id = `${node.session.folder.uri.toString()}#${node.row.root}#${node.row.bundle}`;
    item.description =
      node.row.open === null ? "unreadable" : `${node.row.open} open`;
    item.iconPath = new vscode.ThemeIcon(
      node.published ? "eye" : "git-pull-request",
    );
    item.contextValue = "verdict.bundle";
    return item;
  }
}

function findingItem(
  node: Extract<FindingNode, { kind: "finding" }>,
): vscode.TreeItem {
  const record = node.entry.finding;
  const text = String(record["title"] ?? record["body"] ?? record.sig);
  const item = new vscode.TreeItem(text.split("\n", 1)[0] ?? record.sig);
  const severity = String(record["severity"] ?? "");
  item.description = [
    record.status === "open" ? "" : record.status,
    record.locator,
  ]
    .filter(Boolean)
    .join(" · ");
  item.tooltip = `${severity || "untagged"} · ${record.status} · ${record.sig.slice(0, 8)}\n\n${text}`;
  item.iconPath =
    record.status === "open"
      ? (ICONS[severity] ?? new vscode.ThemeIcon("circle-outline"))
      : new vscode.ThemeIcon("pass");
  item.contextValue = "verdict.finding";
  item.command = openCommand(node.uri, node.entry.range);
  return item;
}

export function openCommand(
  uri: string | null,
  range: LspRange | null,
): vscode.Command | undefined {
  if (!uri) return undefined;
  return {
    title: "Open",
    command: "verdict.internal.open",
    arguments: [uri, range],
  };
}

export async function openLocation(
  uri: string,
  range: LspRange | null,
): Promise<void> {
  const selection = range
    ? new vscode.Range(range.start.line, 0, range.start.line, 0)
    : undefined;
  await vscode.window.showTextDocument(vscode.Uri.parse(uri), { selection });
}

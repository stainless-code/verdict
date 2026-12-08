// Every setting is machine-scoped, so a workspace's settings.json reaches none
// of them.
import * as vscode from "vscode";

function setting<T>(name: string, fallback: T): T {
  return vscode.workspace.getConfiguration("verdict").get<T>(name, fallback);
}

export const config = {
  path: () => setting("path", "").trim(),
  useWorkspaceInstall: () => setting("useWorkspaceInstall", false),
  readOnly: () => setting("readOnly", false),
  agent: () => setting("review.agent", "").trim(),
  maxSeverity: () => setting("status.maxSeverity", "important"),
  /** The `run` opt-ins the operator's settings name, in a stable order. */
  reviewFlags(): string[] {
    const optIns: [string, string][] = [
      ["review.allowShell", "--allow-shell"],
      ["review.allowAgentShell", "--allow-agent-shell"],
      ["review.allowAgentTooling", "--allow-agent-tooling"],
      ["review.allowUnsandboxedReview", "--allow-unsandboxed-review"],
    ];
    return optIns.flatMap(([name, flag]) =>
      setting<boolean>(name, false) === true ? [flag] : [],
    );
  },
};

export function canWrite(): boolean {
  return vscode.workspace.isTrusted && !config.readOnly();
}

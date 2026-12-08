// A bundle's fix patch in the diff view. verdict decides what the patch may
// touch and whether it still applies; this shows its two sides and asks.
import * as vscode from "vscode";
import type { LspData } from "../../ts/src/types.gen.js";
import { explain } from "./cli.js";
import { canWrite } from "./config.js";
import type { Session, Sessions } from "./sessions.js";

const SCHEME = "verdict-patch";

export interface PatchTarget {
  root: string;
  bundle: string;
}

export class PatchPreview
  implements vscode.TextDocumentContentProvider, vscode.Disposable
{
  private readonly texts = new Map<string, string>();
  private readonly registration: vscode.Disposable;
  private round = 0;

  constructor(
    private readonly sessions: Sessions,
    private readonly output: vscode.LogOutputChannel,
  ) {
    this.registration = vscode.workspace.registerTextDocumentContentProvider(
      SCHEME,
      this,
    );
  }

  provideTextDocumentContent(uri: vscode.Uri): string {
    return this.texts.get(uri.toString()) ?? "";
  }

  dispose(): void {
    this.registration.dispose();
  }

  /** Shows the patch, then applies it or closes the preview. */
  async open(session: Session, { root, bundle }: PatchTarget): Promise<void> {
    const data = await this.run(session, "verdict.patch", { root, bundle });
    if (!data) return;
    const files = data.patch ?? [];
    const title = `Fix patch: ${bundle}`;
    // verdict applies all of a patch or none, so a partial preview would show a
    // change nobody can make.
    const blocked = files.find((file) => file.state !== "ready");
    if (blocked) {
      const why =
        blocked.state === "applied" ? "is already applied" : blocked.reason;
      void vscode.window.showWarningMessage(
        `Verdict: the fix patch cannot be applied: ${blocked.path} ${why}`,
      );
      return;
    }
    await this.show(title, files);
    if (!canWrite()) return;
    const count = files.length === 1 ? "1 file" : `${files.length} files`;
    const choice = await vscode.window.showInformationMessage(
      `Apply the fix patch to ${count}?`,
      "Apply",
      "Discard",
    );
    if (!choice) return;
    if (choice === "Apply") {
      await this.run(session, "verdict.applyPatch", {
        root,
        bundle,
        sha256: data.sha256,
      });
    }
    await close(title);
  }

  private async show(
    title: string,
    files: NonNullable<LspData["patch"]>,
  ): Promise<void> {
    const round = ++this.round;
    const sides = files.map((file) => {
      const side = (name: string, text?: string | null): vscode.Uri => {
        const uri = vscode.Uri.from({
          scheme: SCHEME,
          path: `/${file.path}`,
          query: `${round}-${name}`,
        });
        this.texts.set(uri.toString(), text ?? "");
        return uri;
      };
      return [
        vscode.Uri.parse(file.uri),
        side("before", file.before),
        side("after", file.after),
      ] as const;
    });
    const only = sides.length === 1 ? sides[0] : undefined;
    if (only) {
      await vscode.commands.executeCommand(
        "vscode.diff",
        only[1],
        only[2],
        title,
        { preview: false },
      );
    } else if (sides.length > 1) {
      await vscode.commands.executeCommand("vscode.changes", title, sides);
    }
  }

  private async run(
    session: Session,
    command: string,
    argument: object,
  ): Promise<LspData | undefined> {
    try {
      return (await this.sessions.execute(session, command, [argument])).data;
    } catch (error) {
      // The server shows its own refusals; keep the detail in the log.
      this.output.warn(`${command}: ${explain(error)}`);
      return undefined;
    }
  }
}

async function close(title: string): Promise<void> {
  const tabs = vscode.window.tabGroups.all
    .flatMap((group) => group.tabs)
    .filter((tab) => tab.label === title);
  if (tabs.length > 0) await vscode.window.tabGroups.close(tabs);
}

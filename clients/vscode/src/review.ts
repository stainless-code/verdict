// Run a review: verdict's preview and estimate first, the operator's yes, then
// fetch, run and record. Every figure shown is verdict's.
import * as vscode from "vscode";
import type { VerdictClient } from "../../ts/src/client.js";
import { VerdictRefusalError } from "../../ts/src/errors.js";
import type { PreviewData } from "../../ts/src/types.gen.js";
import { client, explain } from "./cli.js";
import { canWrite, config } from "./config.js";
import type { Session, Sessions } from "./sessions.js";

export type ReviewKind = "staged" | "branch" | "pr";

interface Target {
  /** The bundle `run` addresses. */
  bundle: string;
  fetch: [verb: string, args: string[]];
  pr: boolean;
}

// The refusals a --consent-over-budget re-run answers.
const OVER_BUDGET = ["budget-exceeded", "spend-capped", "budget-unknown"];

export class Reviewer implements vscode.Disposable {
  private readonly running = new Set<string>();
  private readonly launched = new Set<AbortController>();

  constructor(
    private readonly sessions: Sessions,
    private readonly output: vscode.LogOutputChannel,
    private readonly done: () => void,
  ) {}

  /** A closing window must not leave a review spending behind it. */
  dispose(): void {
    for (const abort of this.launched) abort.abort();
  }

  async review(kind: ReviewKind): Promise<void> {
    if (!canWrite()) return;
    const session = this.sessions.current();
    if (!session) {
      void vscode.window.showErrorMessage(
        `Verdict: ${this.sessions.problem || "open a folder inside a git checkout"}`,
      );
      return;
    }
    const folder = session.folder.uri.toString();
    if (this.running.has(folder)) {
      void vscode.window.showInformationMessage(
        "Verdict: a review is already running in this folder.",
      );
      return;
    }
    this.running.add(folder);
    try {
      await this.start(session, kind);
    } catch (error) {
      this.fail(error);
    } finally {
      this.running.delete(folder);
      this.done();
    }
  }

  private async start(session: Session, kind: ReviewKind): Promise<void> {
    const verdict = client(session.bin, session.folder);
    const repo = await repository(verdict);
    if (!repo) return;
    const target = await ask(repo, kind);
    if (!target) return;
    const agent =
      config.agent() ||
      (await vscode.window.showInputBox({
        title: "Review agent",
        prompt: "The agent verdict launches (--agent)",
        placeHolder: "claude, codex, …",
        ignoreFocusOut: true,
      }));
    if (!agent) return;
    const flags = config.reviewFlags();

    const [verb, args] = target.fetch;
    const preview = await vscode.window.withProgress(
      {
        location: vscode.ProgressLocation.Notification,
        title: "Verdict: previewing the review",
      },
      () => verdict.run<{ preview: PreviewData }>(verb, [...args, "--preview"]),
    );
    const confirmed = await vscode.window.showWarningMessage(
      "Run this review?",
      {
        modal: true,
        detail: describe(preview.data.preview, preview.warnings, agent, flags),
      },
      "Run Review",
    );
    if (confirmed !== "Run Review") return;

    const finished = await this.launch(verdict, repo, target, agent, flags);
    if (!finished) return;
    this.done();
    if (target.pr) {
      await this.offerPost(verdict, repo, target.bundle);
    } else {
      void vscode.window.showInformationMessage(
        "Verdict: review recorded. See the Findings view.",
      );
      void vscode.commands.executeCommand("verdict.findingsView.focus");
    }
  }

  private launch(
    verdict: VerdictClient,
    repo: string,
    target: Target,
    agent: string,
    flags: string[],
  ): Thenable<boolean> {
    return vscode.window.withProgress(
      {
        location: vscode.ProgressLocation.Notification,
        title: "Verdict review",
        cancellable: true,
      },
      async (progress, token) => {
        const abort = new AbortController();
        this.launched.add(abort);
        token.onCancellationRequested(() => abort.abort());
        const options = {
          signal: abort.signal,
          onStderr: (chunk: string) => {
            for (const line of chunk.split("\n")) {
              if (line.trim() === "") continue;
              this.output.info(line);
              progress.report({ message: line });
            }
          },
        };
        const steps = async (): Promise<void> => {
          const [verb, args] = target.fetch;
          progress.report({ message: "building the bundle" });
          try {
            await verdict.run(verb, args, options);
          } catch (error) {
            if (abort.signal.aborted || !(await consent(error))) throw error;
            await verdict.run(
              verb,
              [...args, "--consent-over-budget"],
              options,
            );
          }
          progress.report({ message: `${agent} is reviewing` });
          await verdict.run(
            "run",
            [
              repo,
              target.bundle,
              "--agent",
              agent,
              "--budget",
              "auto",
              ...flags,
            ],
            options,
          );
          if (!target.pr) {
            progress.report({ message: "recording the findings" });
            await verdict.record([repo, target.bundle], options);
          }
        };
        try {
          // The client starts nothing once the signal is aborted.
          await steps();
        } catch (error) {
          if (!abort.signal.aborted) throw error;
        } finally {
          this.launched.delete(abort);
        }
        if (!abort.signal.aborted) return true;
        void vscode.window.showInformationMessage("Verdict: review canceled.");
        return false;
      },
    );
  }

  // A pull request's findings reach the store only by posting, so offer it,
  // after verdict's own dry run and an explicit yes.
  private async offerPost(
    verdict: VerdictClient,
    repo: string,
    pr: string,
  ): Promise<void> {
    const dry = await verdict.post([repo, pr, "--dry-run"]);
    const detail = [
      `${dry.data.items.length} finding(s), review event ${dry.data.event}.`,
      "This publishes to the pull request host.",
      ...dry.warnings,
    ].join("\n");
    const choice = await vscode.window.showWarningMessage(
      `Post the review to ${repo} #${pr}?`,
      { modal: true, detail },
      "Post Review",
    );
    if (choice !== "Post Review") {
      void vscode.window.showInformationMessage(
        `Verdict: not posted. The review is saved; post it with: verdict post ${repo} ${pr}`,
      );
      return;
    }
    const posted = await verdict.post([repo, pr]);
    void vscode.window.showInformationMessage(
      `Verdict: posted. ${posted.next}`,
    );
  }

  private fail(error: unknown): void {
    this.output.error(explain(error));
    void vscode.window.showErrorMessage(`Verdict: ${explain(error)}`);
  }
}

// verdict infers the repository from the checkout; trend reads nothing else.
async function repository(verdict: VerdictClient): Promise<string | undefined> {
  try {
    return (await verdict.trend()).repo;
  } catch (error) {
    if (!(error instanceof VerdictRefusalError)) throw error;
    return vscode.window.showInputBox({
      title: "Repository",
      prompt: `${error.message} Name it as owner/repo.`,
      ignoreFocusOut: true,
    });
  }
}

async function ask(
  repo: string,
  kind: ReviewKind,
): Promise<Target | undefined> {
  if (kind === "staged") {
    return {
      bundle: "local-vscode-staged",
      fetch: ["fetch-local", [repo, "vscode-staged", "--staged"]],
      pr: false,
    };
  }
  if (kind === "branch") {
    const base = await vscode.window.showInputBox({
      title: "Review this branch",
      prompt: "The base it is compared against",
      value: "main",
      ignoreFocusOut: true,
    });
    if (!base) return undefined;
    return {
      bundle: "local-vscode-branch",
      fetch: ["fetch-local", [repo, "vscode-branch", "--base", base]],
      pr: false,
    };
  }
  const number = await vscode.window.showInputBox({
    title: "Review a pull request",
    prompt: "Pull request number",
    validateInput: (v) => (/^[1-9]\d*$/.test(v) ? undefined : "a number"),
    ignoreFocusOut: true,
  });
  if (!number) return undefined;
  return { bundle: number, fetch: ["fetch", [repo, number]], pr: true };
}

async function consent(error: unknown): Promise<boolean> {
  if (
    !(error instanceof VerdictRefusalError) ||
    !OVER_BUDGET.includes(error.code)
  ) {
    return false;
  }
  const choice = await vscode.window.showWarningMessage(
    "Verdict refused this review on cost.",
    { modal: true, detail: explain(error) },
    "Run Over Budget",
  );
  return choice === "Run Over Budget";
}

export function usd(value: number): string {
  return `$${value !== 0 && value < 0.01 ? value.toPrecision(2) : value.toFixed(2)}`;
}

export function describe(
  preview: PreviewData,
  warnings: string[],
  agent: string,
  flags: string[],
): string {
  const { budget, estimate } = preview;
  const projected = estimate?.projected_usd;
  const lines = [
    `Files: ${preview.files} reviewed, ${preview.excluded.length} withheld`,
    `Depth: ${budget.tier}, ${budget.finders} finder(s)`,
    typeof projected === "number"
      ? `Estimated cost: ${usd(projected)} (from ${estimate?.comparable_runs ?? 0} comparable run(s))`
      : "Estimated cost: unknown (verdict has no comparable priced runs yet)",
    ...(estimate?.groups ?? []).map(
      (g) =>
        `  ${g.group}: ${typeof g.projected_usd === "number" ? usd(g.projected_usd) : "unknown"}`,
    ),
    `Agent: ${agent}`,
    ...(flags.length > 0
      ? [`Opted in by your settings: ${flags.join(" ")}`]
      : []),
    ...warnings,
  ];
  return lines.join("\n");
}

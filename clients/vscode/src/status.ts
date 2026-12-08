// Merge readiness and this month's spend for the published bundle. `gate` and
// `ready` say yes or no; this file only prints their answer.
import * as vscode from "vscode";
import type {
  GateDimension,
  ReadyData,
  ReportMTD,
} from "../../ts/src/types.gen.js";
import { client, explain, repositoryOf, verdictOf } from "./cli.js";
import { config } from "./config.js";
import { usd } from "./review.js";
import type { Sessions } from "./sessions.js";

export interface Readiness {
  text: string;
  lines: string[];
}

// `ready` asks the pull request host, so file churn does not repeat it.
const READY_TTL_MS = 60_000;

export class StatusBar implements vscode.Disposable {
  private readonly item = vscode.window.createStatusBarItem(
    "verdict.status",
    vscode.StatusBarAlignment.Left,
    10,
  );
  private latest: Readiness = { text: "", lines: [] };
  private queue: Promise<unknown> = Promise.resolve();
  private readonly ready = new Map<string, { at: number; data: ReadyData }>();

  constructor(private readonly sessions: Sessions) {
    this.item.name = "Verdict";
    this.item.command = "verdict.showReadiness";
  }

  shown(): Readiness {
    return this.latest;
  }

  /** Recomputes, after any computation already under way. */
  refresh(force = false): Promise<Readiness> {
    const next = this.queue.then(async () => {
      const readiness = await this.compute(force).catch((error: unknown) => ({
        text: "$(question) Verdict",
        lines: [explain(error)],
      }));
      this.latest = readiness;
      if (readiness.text === "") {
        this.item.hide();
      } else {
        this.item.text = readiness.text;
        this.item.tooltip = readiness.lines.join("\n");
        this.item.show();
      }
      return readiness;
    });
    this.queue = next;
    return next;
  }

  async showBreakdown(): Promise<void> {
    const { lines } = await this.refresh(true);
    await vscode.window.showQuickPick(
      lines.map((label) => ({ label })),
      { title: "Verdict merge readiness", placeHolder: "" },
    );
  }

  dispose(): void {
    this.item.dispose();
  }

  private async compute(force: boolean): Promise<Readiness> {
    const session = this.sessions.current();
    if (!session) return { text: "", lines: [] };
    const { published } = await this.sessions.bundles(session);
    if (!published) {
      return {
        text: "$(shield) Verdict: no review",
        lines: ["No recorded review in this folder yet."],
      };
    }
    const verdict = client(session.bin, session.folder);
    const target = [await repositoryOf(verdict, published), published.bundle];
    const lines = [`Bundle: ${published.bundle}`];
    let word = "";
    let icon = "question";

    const severity = config.maxSeverity();
    try {
      const { data } = await verdictOf(
        verdict.gate([...target, "--max-severity", severity, "--live", "skip"]),
      );
      word = data.passed ? "gate passes" : "gate fails";
      icon = data.passed ? "pass" : "error";
      lines.push(`Gate (--max-severity ${severity}): ${word}`);
      lines.push(...data.dimensions.map(dimension));
    } catch (error) {
      lines.push(`Gate: ${explain(error)}`);
    }

    // Asking the host runs `gh` in the checkout, so Restricted Mode does not.
    if (published.pr !== null && vscode.workspace.isTrusted) {
      try {
        const data = await this.readiness(
          `${session.bin}\0${session.folder.uri.fsPath}\0${published.bundle}`,
          () => verdictOf(verdict.ready(target)).then((e) => e.data),
          force,
        );
        word = data.ready ? "ready" : "not ready";
        icon = data.ready ? "pass" : "error";
        lines.push(`Ready: ${data.recommendation}`);
        lines.push(
          ...data.blockers.map(
            (b) => `Blocker: ${Object.values(b).join(" — ")}`,
          ),
        );
      } catch (error) {
        lines.push(`Ready: ${explain(error)}`);
      }
    }

    let spend = "";
    try {
      const { data } = await verdict.report([...target, "--cost"]);
      const mtd = data.cost?.["mtd"] as ReportMTD | undefined;
      if (mtd) {
        spend = spent(mtd);
        lines.push(
          `Spend ${mtd.month}: ${spend || "no priced runs"}` +
            ` (${mtd.known_count} priced, ${mtd.unknown_count} unpriced)`,
        );
        if (typeof mtd.remaining_usd === "number") {
          lines.push(`Budget remaining: ${usd(mtd.remaining_usd)}`);
        }
      }
    } catch (error) {
      lines.push(`Spend: ${explain(error)}`);
    }

    const label = word ? `Verdict: ${word}` : "Verdict";
    return {
      text: `$(${icon}) ${label}${spend ? ` · ${spend}` : ""}`,
      lines,
    };
  }

  private async readiness(
    key: string,
    ask: () => Promise<ReadyData>,
    force: boolean,
  ): Promise<ReadyData> {
    const cached = this.ready.get(key);
    if (!force && cached && Date.now() - cached.at < READY_TTL_MS) {
      return cached.data;
    }
    const data = await ask();
    this.ready.set(key, { at: Date.now(), data });
    return data;
  }
}

function dimension(d: GateDimension): string {
  return `  ${d.id}: ${d.status} — ${d.detail}`;
}

function spent(mtd: ReportMTD): string {
  const cap = mtd.monthly_cap_usd;
  const known = mtd.known_usd;
  if (typeof known !== "number") {
    return typeof cap === "number" ? `budget ${usd(cap)}` : "";
  }
  return typeof cap === "number"
    ? `${usd(known)} of ${usd(cap)}`
    : `${usd(known)} this month`;
}

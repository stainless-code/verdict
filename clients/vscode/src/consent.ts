import * as vscode from "vscode";
import { VerdictRefusalError } from "../../ts/src/errors.js";
import { explain } from "./cli.js";

const OVER_BUDGET = [
  "budget-exceeded",
  "budget-unknown",
  "budget-unpriceable",
  "spend-capped",
];

/**
 * Runs the steps of one review, and asks when one of them is refused on cost.
 * A yes holds for the rest of that review, but only for the reasons it was
 * given to: another limit, or one more beside it, asks again.
 */
export class Consent {
  private readonly given = new Set<string>();

  async run(
    step: (consent: string[]) => Promise<unknown>,
    signal: AbortSignal,
  ): Promise<void> {
    try {
      await step([]);
    } catch (error) {
      if (signal.aborted || !(await this.to(error))) throw error;
      await step(["--consent-over-budget"]);
    }
  }

  private async to(error: unknown): Promise<boolean> {
    if (
      !(error instanceof VerdictRefusalError) ||
      !OVER_BUDGET.includes(error.code)
    ) {
      return false;
    }
    const reasons = explain(error);
    if (this.given.has(reasons)) return true;
    const choice = await vscode.window.showWarningMessage(
      "Verdict refused this review on cost.",
      { modal: true, detail: reasons },
      "Run Over Budget",
    );
    if (choice !== "Run Over Budget") return false;
    this.given.add(reasons);
    return true;
  }
}

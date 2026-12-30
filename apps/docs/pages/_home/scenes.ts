/**
 * What the home page shows of Verdict: six reviews of one small change. What the agent
 * wrote is the review that was handed to the released Verdict, and the answer is what it
 * said (`bun run scenes`). The object in `_signature/` only draws this.
 */
import fixed from "../../../examples/reviews/fixed.json";
import halfRead from "../../../examples/reviews/half-read.json";
import looksGood from "../../../examples/reviews/looks-good.json";
import madeUp from "../../../examples/reviews/made-up.json";
import notAsked from "../../../examples/reviews/not-asked.json";
import real from "../../../examples/reviews/real.json";
import answers from "./answers.json";

/** From which severity on a finding stops the merge. */
export const RULES = ["critical", "important", "informational"] as const;
export type Rule = (typeof RULES)[number];

export type SceneId = keyof typeof answers;
type CheckId = "findings" | "coverage" | "live_threads" | "spec" | "evidence";
type Status = "pass" | "fail" | "skip" | "unknown";

export interface Check {
  id: CheckId;
  status: Status;
  detail: string;
}

export interface Answer {
  passed: boolean;
  exit: number;
  checks: readonly Check[];
}

export interface Scene {
  id: SceneId;
  label: string;
  text: string;
  /** The version of the file that is reviewed, a folder of `apps/examples/shop`. */
  change: "change" | "fixed";
  /** What the agent wrote. */
  said: string;
  claim: string;
  quote?: string;
  /** Points of the issue, and whether the code does them. */
  points?: readonly { text: string; isMet: boolean }[];
  /** The line that it names, and the lines that it didn't read. */
  line?: number;
  unread?: readonly number[];
  /** Between the file and the review: do they fit? */
  sign: string;
  signLabel: string;
  because: { no: string; yes: string };
}

export const answersOf = (id: SceneId): Record<Rule, Answer> =>
  answers[id] as Record<Rule, Answer>;

/** The names of the checks on the plate. */
export const CHECKS: Record<CheckId, string> = {
  findings: "Findings",
  coverage: "Coverage",
  live_threads: "Threads",
  spec: "Issue",
  evidence: "Evidence",
};

const foundIn = ({
  findings: [finding],
}: typeof madeUp | typeof real): Pick<
  Scene,
  "claim" | "line" | "quote" | "said"
> => {
  const { claim, line, quote, severity } = finding!;
  return {
    claim,
    line,
    quote,
    said: `Your agent wrote: ${severity}, line ${line}`,
  };
};

const READ_ALL = "Everything was read, and nothing is open.";

export const scenes: readonly Scene[] = [
  {
    id: "made-up",
    label: "A made-up line",
    text: "Sounds right, doesn’t it? But the line that your agent quotes isn’t in the file.",
    change: "change",
    ...foundIn(madeUp),
    sign: "≠",
    signLabel: "The quote isn’t what the file says",
    because: { no: "There is no such line in cart.js.", yes: READ_ALL },
  },
  {
    id: "real",
    label: "A real bug",
    text: "This one is true, and its line is there. What stops a merge is your rule. Change it on the plate.",
    change: "change",
    ...foundIn(real),
    sign: "=",
    signLabel: "The quote is what the file says",
    because: {
      no: "An important finding is open.",
      yes: "Your rule lets important findings through.",
    },
  },
  {
    id: "looks-good",
    label: "“Looks good”",
    text: "Easy to write. Verdict wants to see one line from each part of the change.",
    change: "change",
    said: "Your agent wrote",
    claim: looksGood.summary,
    sign: "?",
    signLabel: "The review shows no line",
    because: { no: "Nothing shows that it was read.", yes: READ_ALL },
  },
  {
    id: "half-read",
    label: "Half of it read",
    text: "Your agent says that it read lines 1 to 4. The bug is in line 6.",
    change: "change",
    said: "Your agent wrote",
    claim: halfRead.summary,
    quote: halfRead.receipts[0]!.quote,
    line: 2,
    unread: [5, 6, 7],
    sign: "4/7",
    signLabel: "Four of seven lines were read",
    because: { no: "Three of seven lines weren’t read.", yes: READ_ALL },
  },
  {
    id: "not-asked",
    label: "Not as asked",
    text: "The code works. But the issue asked for two things, and one of them is missing.",
    change: "fixed",
    said: "Your agent compared it with the issue",
    claim: "Two things were asked for",
    points: notAsked.spec_checks.map(({ item, status }) => ({
      text: item,
      isMet: status === "met",
    })),
    line: 6,
    sign: "1/2",
    signLabel: "One of two points of the issue is there",
    because: { no: "The issue asks for more than this.", yes: READ_ALL },
  },
  {
    id: "fixed",
    label: "Fixed",
    text: "The bug is gone, and the same words come with the line that was read.",
    change: "fixed",
    said: "Your agent wrote",
    claim: fixed.summary,
    quote: fixed.receipts[0]!.quote,
    line: 6,
    sign: "=",
    signLabel: "The quote is what the file says",
    because: { no: "", yes: READ_ALL },
  },
];

export interface Row {
  mark: "" | "+" | "-";
  /** Its number in the new file. A line that is gone has none. */
  number?: number;
  code: string;
}

/** The change as a reader knows it. Both versions have the same number of lines. */
export function rowsOf(before: string, after: string): Row[] {
  const old = before.trimEnd().split("\n");
  return after
    .trimEnd()
    .split("\n")
    .flatMap((code, index): Row[] => {
      const number = index + 1;
      const was = old[index]!;
      return was === code
        ? [{ mark: "", number, code }]
        : [
            { mark: "-", code: was },
            { mark: "+", number, code },
          ];
    });
}

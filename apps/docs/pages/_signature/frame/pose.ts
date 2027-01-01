/**
 * What the object shows of a review: which levers are over, and the words on them. It is
 * worked out from the recorded answers when the site is built, so nothing decides here.
 */
import { answersOf, RULES } from "../../_home/scenes";
import type { Check, Rule, Scene } from "../../_home/scenes";

/** The levers of the frame, from left to right. The last one of the frame is the merge. */
export const LEVERS = [
  { id: "coverage", name: "Read" },
  { id: "evidence", name: "Quote" },
  { id: "spec", name: "Issue" },
  { id: "findings", name: "Findings" },
] as const;

export interface Lever {
  name: string;
  /** Two words on its plate. */
  says: string;
  isOver: boolean;
}

export interface Pose {
  levers: readonly Lever[];
  /** Above: what the agent quotes. */
  quote?: string;
  /** Below: where it says that the line is, and what stands there. */
  place: string;
  code?: string;
  fits: boolean;
  sign: string;
  passed: boolean;
}

type Id = (typeof LEVERS)[number]["id"];

const wordsFor = (
  scene: Scene,
  rule: Rule,
  id: Id,
  status: Check["status"],
  lines: number,
  quote: string | undefined,
): string => {
  const isOver = status === "pass";
  if (id === "coverage") {
    // The review says that it read all of it, and shows no line.
    if (isOver && !quote) return "claimed";
    return `${lines - (isOver ? 0 : (scene.unread?.length ?? 0))} of ${lines}`;
  }
  if (id === "evidence") {
    if (!quote) return "no line";
    return isOver ? "is there" : "not there";
  }
  if (id === "spec") {
    const { points } = scene;
    if (!points) return "not given";
    return `${points.filter(({ isMet }) => isMet).length} of ${points.length}`;
  }
  if (status === "unknown") return "unknown";
  if (!isOver) return "1 open";
  const strictest = answersOf(scene.id).informational.checks;
  const hasFinding = strictest.some(
    (check) => check.id === "findings" && check.status !== "pass",
  );
  return hasFinding ? `none ${rule}` : "none open";
};

/** `file` is the version of the file that was reviewed. */
export const poseOf = (scene: Scene, rule: Rule, file: string): Pose => {
  const lines = file.trimEnd().split("\n");
  const { checks, passed } = answersOf(scene.id)[rule];
  const code = scene.line ? lines[scene.line - 1]!.trim() : undefined;
  // A review that goes through the points of an issue quotes the line that it names.
  const quote = scene.quote ?? (scene.points ? code : undefined);
  return {
    levers: LEVERS.map(({ id, name }) => {
      const { status } = checks.find((check) => check.id === id)!;
      return {
        name,
        says: wordsFor(scene, rule, id, status, lines.length, quote),
        isOver: status === "pass",
      };
    }),
    ...(quote !== undefined && { quote }),
    place: scene.line ? `line ${scene.line}` : `${lines.length} lines`,
    ...(code !== undefined && { code }),
    fits: quote !== undefined && quote === code,
    sign: scene.sign,
    passed,
  };
};

export const posesOf = (scene: Scene, file: string): Record<Rule, Pose> =>
  Object.fromEntries(
    RULES.map((rule) => [rule, poseOf(scene, rule, file)]),
  ) as Record<Rule, Pose>;

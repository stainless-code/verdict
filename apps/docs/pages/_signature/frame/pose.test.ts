import { expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";

import answers from "../../_home/answers.json";
import { RULES, scenes } from "../../_home/scenes";
import type { Rule, SceneId } from "../../_home/scenes";
import { poseOf } from "./pose";

const shop = join(import.meta.dirname, "../../../../examples/shop");
const poseFor = (id: SceneId, rule: Rule = "important") => {
  const scene = scenes.find((one) => one.id === id)!;
  const file = join(shop, scene.change, "cart.js");
  return poseOf(scene, rule, readFileSync(file, "utf8"));
};
/** As the plates read, with a ! on a lever that isn't over. */
const plates = (id: SceneId, rule?: Rule) =>
  poseFor(id, rule).levers.map(
    ({ name, says, isOver }) => `${name}: ${says}${isOver ? "" : "!"}`,
  );

test("a made-up line is not there, and its finding can't be judged", () => {
  expect(plates("made-up")).toEqual([
    "Read: 7 of 7",
    "Quote: not there!",
    "Issue: not given",
    "Findings: unknown!",
  ]);
  expect(poseFor("made-up")).toMatchObject({
    quote: "sum += String(item.price);",
    code: "sum += item.price * item.quantity;",
    place: "line 4",
    fits: false,
    passed: false,
  });
});

test("a real line fits, and the finding holds the merge until the rule lets it", () => {
  expect(plates("real")).toEqual([
    "Read: 7 of 7",
    "Quote: is there",
    "Issue: not given",
    "Findings: 1 open!",
  ]);
  expect(poseFor("real")).toMatchObject({ fits: true, passed: false });
  expect(plates("real", "critical").at(-1)).toBe("Findings: none critical");
  expect(poseFor("real", "critical").passed).toBe(true);
});

test("no line, unread lines and a missing point are each on their own lever", () => {
  expect(plates("looks-good").slice(0, 2)).toEqual([
    "Read: claimed",
    "Quote: no line!",
  ]);
  expect(poseFor("looks-good").quote).toBeUndefined();
  expect(plates("half-read").slice(0, 2)).toEqual([
    "Read: 4 of 7!",
    "Quote: is there",
  ]);
  expect(plates("not-asked")[2]).toBe("Issue: 1 of 2!");
  expect(poseFor("not-asked")).toMatchObject({ fits: true, passed: false });
});

test("with the fix, every lever is over", () => {
  expect(plates("fixed").join()).not.toContain("!");
  expect(poseFor("fixed")).toMatchObject({ fits: true, passed: true });
});

test("each lever of each review stands where the recorded answer put it", () => {
  for (const { id } of scenes) {
    for (const rule of RULES) {
      const { checks, passed } = answers[id][rule];
      const passes = (check: string) =>
        checks.find((one) => one.id === check)!.status === "pass";
      const pose = poseFor(id, rule);
      expect(
        pose.levers.map(({ isOver }) => isOver),
        `${id}, ${rule}`,
      ).toEqual(["coverage", "evidence", "spec", "findings"].map(passes));
      expect(pose.passed, `${id}, ${rule}`).toBe(passed);
    }
  }
});

test("the words on a lever fit to where it stands, in every review", () => {
  expect(
    Object.fromEntries(scenes.map(({ id }) => [id, plates(id)])),
  ).toMatchObject({
    "looks-good": [
      "Read: claimed",
      "Quote: no line!",
      "Issue: not given",
      "Findings: none open",
    ],
    "half-read": [
      "Read: 4 of 7!",
      "Quote: is there",
      "Issue: not given",
      "Findings: none open",
    ],
    "not-asked": [
      "Read: 7 of 7",
      "Quote: is there",
      "Issue: 1 of 2!",
      "Findings: none open",
    ],
    fixed: [
      "Read: 7 of 7",
      "Quote: is there",
      "Issue: not given",
      "Findings: none open",
    ],
  });
});

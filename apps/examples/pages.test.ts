import { expect, test } from "bun:test";

import { difference, excerpt, GATE, harmOf, stepsOf } from "./pages";

test("a page is a story of files and commands", () => {
  const page = [
    "{/* shop: change */}",
    '```js title="cart.js"\nconst a = 1;\n```',
    "```sh\nverdict gate\n```",
    "```text\ngate: PASS\n```",
    "{/* not run: posts */}",
    "```sh\nverdict post\n```",
  ].join("\n\n");
  expect(stepsOf(page)).toEqual([
    { kind: "shop", name: "change" },
    { kind: "file", name: "cart.js", text: "const a = 1;\n" },
    { kind: "run", command: "verdict gate", printed: "gate: PASS" },
    { kind: "skipped", reason: "posts", command: "verdict post" },
  ]);
});

test("what follows a situation is what the gate says about it", () => {
  expect(stepsOf("{/* shop: real */}\n\n```text\ngate: FAIL\n```")).toEqual([
    { kind: "shop", name: "real" },
    { kind: "run", command: GATE, printed: "gate: FAIL" },
  ]);
  expect(() => stepsOf("```text\ngate: FAIL\n```")).toThrow("nothing printed");
});

test("a block needs one of the known reasons not to be run", () => {
  expect(() => stepsOf("{/* not run: too slow */}")).toThrow("none of");
});

test("what a script has written isn't run, and nothing is printed twice", () => {
  const page = "{/* shop: real */}\n\n```sh\nverdict next\n```\n\n";
  const help = "```text\nnext <owner/repo> <pr>\n```\n\n";
  expect(stepsOf(`${page}{/* written: help */}\n\n${help}{/* end */}`)).toEqual(
    [
      { kind: "shop", name: "real" },
      { kind: "run", command: "verdict next" },
    ],
  );
  expect(() => stepsOf(page + help + help)).toThrow("printed twice");
});

test("a line that wasn't printed is found", () => {
  const output = "one\ntwo at 2026-12-30T10:00:00Z\nthree";
  expect(difference("one\ntwo at 2027-01-01T00:00:00Z\nthree", output)).toBe(
    undefined,
  );
  expect(
    difference(
      "backtest mine 2cd0c07-90d  (90d 2cd0c07..HEAD 2cd0c07)",
      "backtest mine ecedcfe-90d  (90d ecedcfe..HEAD ecedcfe)",
    ),
  ).toBe(undefined);
  expect(difference("mtd: 2026-12 known $1", "mtd: 2027-01 known $1")).toBe(
    undefined,
  );
  expect(difference("mtd: 2026-12 known $1", "mtd: 2027-01 known $2")).toBe(
    "mtd: 2026-12 known $1",
  );
  expect(difference("one\n…\nthree", output)).toBe(undefined);
  expect(difference("…\ntwo hundred\n…", output)).toBe("two hundred");
  expect(difference("one\nthree", output)).toBe("three");
  expect(difference("one", output)).toContain("more:");
});

test("a question mark asks for all lines, or for some", () => {
  expect(excerpt("?", "one\ntwo")).toBe("one\ntwo");
  expect(excerpt("? two|four", "one\ntwo\nthree\nfour\nfive")).toBe(
    "…\ntwo\n…\nfour\n…",
  );
  expect(() => excerpt("? six", "one\ntwo")).toThrow("nothing printed six");
  expect(difference("…", "one")).toBeDefined();
});

test("a block that is pasted into a real project harms nothing there", () => {
  for (const bad of [
    "printf 'KEY=1\\n' > .env",
    "git add .",
    "git add -A",
    "git add .verdict && git commit -qm 'A limit'",
    "git commit -qam 'One more line'",
    "rm -rf build",
  ]) {
    expect(harmOf(bad)).toHaveLength(1);
  }
  for (const good of [
    "git add cart.js",
    "git add .verdict/config.json",
    'git commit -qm "A limit" -- .verdict/config.json',
    "glab issue view 12 > issue-12.md",
    'verdict triage a/b c --rationale "1 > 0"',
    "verdict gate a/b c 2>/dev/null",
    'echo "// One more line" >> cart.js',
  ]) {
    expect(harmOf(good)).toEqual([]);
  }
});

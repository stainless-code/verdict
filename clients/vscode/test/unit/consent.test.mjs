import { beforeEach, expect, mock, test } from "bun:test";
import { exported } from "./editor.mjs";

let asked = [];
let answer = "Run Over Budget";

mock.module("vscode", () => ({
  ...exported,
  window: {
    showWarningMessage: async (_message, options) => {
      asked.push(options.detail);
      return answer;
    },
  },
  workspace: { isTrusted: true, getConfiguration: () => ({ get() {} }) },
}));

const { Consent } = await import("../../src/consent.ts");
const { VerdictRefusalError } = await import("../../../ts/src/errors.ts");

const refusal = (code) => new VerdictRefusalError(code.split(": ")[0], code);

/** A step that is refused with code until it is allowed to go over budget. */
const refusedWith = (code, calls) => async (yes) => {
  calls.push(yes);
  if (yes.length === 0) throw refusal(code);
};

const open = new AbortController().signal;

beforeEach(() => {
  asked = [];
  answer = "Run Over Budget";
});

test.each(["budget-unknown", "budget-unpriceable", "spend-capped"])(
  "a run refused with %s starts after a yes",
  async (code) => {
    const calls = [];
    await new Consent().run(refusedWith(code, calls), open);
    expect(calls).toEqual([[], ["--consent-over-budget"]]);
    expect(asked).toHaveLength(1);
  },
);

test("a no, another refusal and a canceled review start nothing more", async () => {
  const canceled = new AbortController();
  canceled.abort();
  for (const [code, said, signal] of [
    ["budget-unknown", undefined, open],
    ["agent-failed", "Run Over Budget", open],
    ["budget-unknown", "Run Over Budget", canceled.signal],
  ]) {
    answer = said;
    const calls = [];
    const run = new Consent().run(refusedWith(code, calls), signal);
    await expect(run).rejects.toHaveProperty("code", code);
    expect(calls).toEqual([[]]);
  }
});

test("a yes holds for its reasons only", async () => {
  const consent = new Consent();
  const calls = [];
  const both = "budget-unknown: the cost is unknown; and the ceiling is over";
  await consent.run(refusedWith("budget-unknown", calls), open);
  await consent.run(refusedWith("budget-unknown", calls), open);
  expect(asked).toHaveLength(1);
  await consent.run(refusedWith(both, calls), open);
  expect(asked).toHaveLength(2);
  expect(asked[1]).toContain("and the ceiling is over");
  await consent.run(refusedWith("spend-capped", calls), open);
  expect(asked).toHaveLength(3);
});

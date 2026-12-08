// What the preview opens for a patch verdict would refuse. The editor is a
// stand-in that records what it was asked to show.
import { beforeEach, expect, mock, test } from "bun:test";
import { exported } from "./editor.mjs";

let opened = [];
let warnings = [];
let offers = [];

const uri = (parts) => ({ ...parts, toString: () => JSON.stringify(parts) });

mock.module("vscode", () => ({
  ...exported,
  Uri: { from: uri, parse: (value) => uri({ value }) },
  commands: { executeCommand: async (command) => void opened.push(command) },
  window: {
    showWarningMessage: (message) => void warnings.push(message),
    showInformationMessage: async (message) => void offers.push(message),
    tabGroups: { all: [], close: async () => {} },
  },
  workspace: {
    isTrusted: true,
    getConfiguration: () => ({ get: (_, fallback) => fallback }),
    registerTextDocumentContentProvider: () => ({ dispose() {} }),
  },
}));

const { PatchPreview } = await import("../../src/patch.ts");

const file = (path, state, reason) => ({
  path,
  uri: `file:///w/${path}`,
  op: "modify",
  state,
  reason,
  before: "one\n",
  after: "two\n",
});

const preview = (...patch) =>
  new PatchPreview(
    { execute: async () => ({ data: { sha256: "s", patch } }) },
    { warn() {} },
  ).open({}, { root: "r", bundle: "local-1" });

beforeEach(() => {
  opened = [];
  warnings = [];
  offers = [];
});

for (const [state, reason, why] of [
  [
    "stale",
    "changed since the patch was made",
    "changed since the patch was made",
  ],
  ["applied", undefined, "is already applied"],
]) {
  test(`one ${state} file shows no side of the patch`, async () => {
    await preview(
      file("a.txt", "ready"),
      file("b.txt", "ready"),
      file("c.txt", state, reason),
    );
    expect(opened).toEqual([]);
    expect(offers).toEqual([]);
    expect(warnings).toEqual([
      `Verdict: the fix patch cannot be applied: c.txt ${why}`,
    ]);
  });
}

test("a patch whose files are all ready is shown, then offered", async () => {
  await preview(file("a.txt", "ready"), file("b.txt", "ready"));
  expect(opened).toEqual(["vscode.changes"]);
  expect(offers).toEqual(["Apply the fix patch to 2 files?"]);
  expect(warnings).toEqual([]);
});

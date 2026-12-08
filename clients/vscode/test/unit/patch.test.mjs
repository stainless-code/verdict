// What the preview opens, closes and keeps. The editor is a stand-in with real
// tab bookkeeping; a multi-file diff's input is shaped as VS Code passes it.
import { beforeEach, expect, mock, test } from "bun:test";
import { exported } from "./editor.mjs";

let tabs = [];
let listeners = [];
let warnings = [];
let messages = [];
let choices = [];
let ran = [];

const uri = (parts) => ({ ...parts, toString: () => JSON.stringify(parts) });

const closeTabs = async (closed) => {
  tabs = tabs.filter((tab) => !closed.includes(tab));
  for (const listener of listeners) listener({ closed });
};

mock.module("vscode", () => ({
  ...exported,
  Uri: { from: uri, parse: (value) => uri({ value }) },
  commands: {
    executeCommand: async (command, ...args) => {
      const input =
        command === "vscode.diff"
          ? { original: args[0], modified: args[1] }
          : {
              textDiffs: args[1].map(([, original, modified]) => ({
                original,
                modified,
              })),
            };
      const label = command === "vscode.diff" ? args[2] : args[0];
      tabs.push({ label, input });
    },
  },
  window: {
    showWarningMessage: (message) => void warnings.push(message),
    showInformationMessage: async (message, ...buttons) => {
      messages.push([message, ...buttons]);
      return buttons.length > 0 ? choices.shift() : undefined;
    },
    tabGroups: {
      get all() {
        return [{ tabs }];
      },
      close: closeTabs,
      onDidChangeTabs: (listener) => {
        listeners.push(listener);
        return {
          dispose: () => (listeners = listeners.filter((l) => l !== listener)),
        };
      },
    },
  },
  workspace: {
    isTrusted: true,
    getConfiguration: () => ({ get: (_, fallback) => fallback }),
    registerTextDocumentContentProvider: () => ({ dispose() {} }),
  },
}));

const { PatchPreview } = await import("../../src/patch.ts");

const file = (path, state = "ready", reason) => ({
  path,
  uri: `file:///w/${path}`,
  op: "modify",
  state,
  reason,
  before: `${path} before\n`,
  after: `${path} after\n`,
});

function previewer() {
  let patch = [];
  const view = new PatchPreview(
    {
      execute: async (_, command) => {
        ran.push(command);
        return { data: { sha256: "s", patch } };
      },
    },
    { warn() {} },
  );
  view.preview = (...files) => {
    patch = files;
    return view.open({}, { root: "r", bundle: "local-1" });
  };
  return view;
}

const sides = (tab) =>
  (tab.input.textDiffs ?? [tab.input]).flatMap((d) => [d.original, d.modified]);
const texts = (view, uris) =>
  uris.map((u) => view.provideTextDocumentContent(u));

beforeEach(() => {
  tabs = [];
  listeners = [];
  warnings = [];
  messages = [];
  choices = [];
  ran = [];
});

for (const [name, files, why] of [
  [
    "a stale file",
    [file("a.txt"), file("c.txt", "stale", "changed since the patch was made")],
    "changed since the patch was made",
  ],
  [
    "an applied file among ready ones",
    [file("a.txt"), file("c.txt", "applied")],
    "is already applied",
  ],
]) {
  test(`${name} shows no side of the patch`, async () => {
    await previewer().preview(...files);
    expect(tabs).toEqual([]);
    expect(messages).toEqual([]);
    expect(warnings).toEqual([
      `Verdict: the fix patch cannot be applied: c.txt ${why}`,
    ]);
  });
}

test("a patch whose files are all ready is shown, then offered", async () => {
  await previewer().preview(file("a.txt"), file("b.txt"));
  expect(tabs).toHaveLength(1);
  expect(messages).toEqual([
    ["Apply the fix patch to 2 files?", "Apply", "Discard"],
  ]);
  expect(warnings).toEqual([]);
});

test("a patch the files already hold is shown, with nothing to apply", async () => {
  const view = previewer();
  await view.preview(file("a.txt", "applied"), file("b.txt", "applied"));
  expect(tabs).toHaveLength(1);
  expect(texts(view, sides(tabs[0]))).toEqual([
    "a.txt before\n",
    "a.txt after\n",
    "b.txt before\n",
    "b.txt after\n",
  ]);
  expect(messages).toEqual([
    [
      "Verdict: the fix patch is already applied; the diff shows what it changed.",
    ],
  ]);
  expect(warnings).toEqual([]);
  expect(ran).toEqual(["verdict.patch"]);
});

for (const [name, files] of [
  ["one file", [file("a.txt")]],
  ["two files", [file("a.txt"), file("b.txt")]],
]) {
  for (const choice of ["Apply", "Discard"]) {
    test(`${choice} closes only its own preview of ${name}`, async () => {
      const view = previewer();
      await view.preview(...files);
      const [other] = tabs;
      choices = [choice];
      await view.preview(...files);
      expect(tabs).toEqual([other]);
      expect(texts(view, sides(other))).not.toContain("");
    });

    test(`${choice} releases the texts of ${name}`, async () => {
      const view = previewer();
      let shown;
      listeners.push(({ closed }) => (shown = closed.flatMap(sides)));
      choices = [choice];
      await view.preview(...files);
      expect(texts(view, shown)).toEqual(shown.map(() => ""));
    });
  }

  test(`closing the tab of ${name} releases its texts`, async () => {
    const view = previewer();
    await view.preview(...files);
    const shown = sides(tabs[0]);
    expect(texts(view, shown)).not.toContain("");
    await closeTabs([...tabs]);
    expect(texts(view, shown)).toEqual(shown.map(() => ""));
  });
}

test("a preview shown twice keeps its texts until the last tab closes", async () => {
  const view = previewer();
  await view.preview(file("a.txt"));
  const shown = sides(tabs[0]);
  tabs.push({ ...tabs[0] });
  await closeTabs([tabs[0]]);
  expect(texts(view, shown)).not.toContain("");
  await closeTabs([...tabs]);
  expect(texts(view, shown)).toEqual(["", ""]);
});

test("dispose releases every text and stops watching tabs", async () => {
  const view = previewer();
  await view.preview(file("a.txt"));
  const shown = sides(tabs[0]);
  view.dispose();
  expect(texts(view, shown)).toEqual(["", ""]);
  expect(listeners).toEqual([]);
});

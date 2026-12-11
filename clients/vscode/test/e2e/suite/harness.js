// A few helpers and a test list: the editor needs no test framework.
const vscode = require("vscode");
const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const {
  existsSync,
  readFileSync,
  statSync,
  writeFileSync,
} = require("node:fs");
const { join } = require("node:path");

const root = process.env.VV_ROOT;
const workspace = process.env.VV_WORKSPACE;

async function until(what, check, timeout = 60_000) {
  const deadline = Date.now() + timeout;
  let last;
  for (;;) {
    try {
      const value = await check();
      if (value) return value;
    } catch (error) {
      last = error;
    }
    if (Date.now() > deadline) {
      throw new Error(
        `timed out waiting for ${what}${last ? `: ${last.message}` : ""}`,
      );
    }
    await new Promise((resolve) => setTimeout(resolve, 200));
  }
}

// The dialogs the extension raises, answered by the test. `answers` maps a
// message pattern to the button to press; anything unmatched is dismissed.
function dialogs() {
  const seen = [];
  const answers = [];
  const inputs = [];
  const original = {};
  const reply =
    (kind) =>
    (message, ...rest) => {
      const options = rest[0] && typeof rest[0] === "object" ? rest[0] : {};
      seen.push({ kind, message, detail: options.detail ?? "" });
      const answer = answers.find((a) => a.pattern.test(message));
      return Promise.resolve(answer?.button);
    };
  for (const name of [
    "showWarningMessage",
    "showInformationMessage",
    "showErrorMessage",
  ]) {
    original[name] = vscode.window[name];
    vscode.window[name] = reply(name);
  }
  original.showInputBox = vscode.window.showInputBox;
  vscode.window.showInputBox = () => Promise.resolve(inputs.shift());
  return {
    seen,
    answer: (pattern, button) => answers.push({ pattern, button }),
    type: (...values) => inputs.push(...values),
    find: (pattern) => seen.find((d) => pattern.test(d.message)),
    restore: () => Object.assign(vscode.window, original),
  };
}

async function api() {
  const extension = vscode.extensions.getExtension(
    "stainless-code.verdict-vscode",
  );
  assert.ok(extension, "the extension is not installed");
  return extension.activate();
}

// Every node of a tree, as the view would show it.
async function walk(provider, node) {
  const rows = [];
  for (const child of await provider.getChildren(node)) {
    const item = provider.getTreeItem(child);
    rows.push({ node: child, item, label: String(item.label) });
    if (child.kind === "bundle" || child.kind === "file") {
      rows.push(...(await walk(provider, child)));
    }
  }
  return rows;
}

const read = (path) => (existsSync(path) ? readFileSync(path, "utf8") : "");
const size = (path) => (existsSync(path) ? statSync(path).size : 0);

// A fix patch exactly as `verdict fix` writes it: a pass over a worktree that
// holds the change, which is then taken out again.
async function fixPatch(bundle, from, to) {
  const notes = join(workspace, "notes.txt");
  const base = read(notes);
  writeFileSync(notes, base.replace(from, to));
  execFileSync(process.env.VV_VERDICT, ["fix", "acme/app", bundle], {
    cwd: workspace,
    stdio: ["ignore", "ignore", "inherit"],
  });
  writeFileSync(notes, base);
  await reread(notes, base);
  return base;
}

// The editor can read a change after the test has already taken it out again,
// so waiting for the old text proves nothing: make it read the file now.
async function reread(path, expected) {
  const document = await vscode.workspace.openTextDocument(
    vscode.Uri.file(path),
  );
  await vscode.window.showTextDocument(document);
  await vscode.commands.executeCommand("workbench.action.files.revert");
  await until(
    "the editor to hold the file",
    () => !document.isDirty && document.getText() === expected,
  );
}

// The labels of the tabs opened while `work` runs.
async function tabsDuring(work) {
  const labels = [];
  const watching = vscode.window.tabGroups.onDidChangeTabs((event) =>
    labels.push(...event.opened.map((tab) => tab.label)),
  );
  try {
    await work();
  } finally {
    watching.dispose();
  }
  return labels;
}

module.exports = {
  fixPatch,
  reread,
  tabsDuring,
  vscode,
  assert,
  until,
  dialogs,
  api,
  walk,
  read,
  size,
  root,
  workspace,
  file: (...parts) => join(workspace, ...parts),
};

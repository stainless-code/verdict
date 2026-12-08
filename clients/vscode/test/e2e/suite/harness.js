// A few helpers and a test list: the editor needs no test framework.
const vscode = require("vscode");
const assert = require("node:assert/strict");
const { existsSync, readFileSync, statSync } = require("node:fs");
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
  const extension = vscode.extensions.getExtension("stainless-code.verdict");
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

module.exports = {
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

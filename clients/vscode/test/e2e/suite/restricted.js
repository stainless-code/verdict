// Restricted Mode: everything reads, nothing runs or writes, and no binary the
// workspace holds is used, even one first on PATH.
const { execFileSync } = require("node:child_process");
const { mkdirSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");
const h = require("./harness.js");
const cdp = require("./cdp.js");

const { vscode, assert } = h;
const notes = () => vscode.Uri.file(h.file("notes.txt"));
const store = () =>
  h.file(".verdict", "state", "local-seeded", "findings.json");

const tests = [];
const test = (name, run) => tests.push({ name, run });

test("the server is read-only and comes from outside the workspace", async ({
  api,
}) => {
  assert.equal(vscode.workspace.isTrusted, false);
  const sessions = api.sessions.list();
  assert.equal(sessions.length, 1, api.sessions.problem);
  assert.equal(sessions[0].bin, join(h.root, "tools", "verdict"));
  assert.deepEqual(sessions[0].args, [
    "lsp",
    "--root",
    h.workspace,
    "--read-only",
  ]);
  assert.equal(
    h.read(join(h.root, "planted.log")),
    "",
    "a workspace binary ran",
  );
});

test("findings read, with no quick fix", async ({ api }) => {
  await vscode.window.showTextDocument(
    await vscode.workspace.openTextDocument(notes()),
  );
  const diagnostic = await h.until("the diagnostic", () =>
    vscode.languages
      .getDiagnostics(notes())
      .find((d) => d.source === "verdict" && /drops the value/.test(d.message)),
  );
  const actions = await vscode.commands.executeCommand(
    "vscode.executeCodeActionProvider",
    notes(),
    diagnostic.range,
  );
  assert.deepEqual(
    actions.filter((a) => /verdict/.test(a.title)),
    [],
  );
  const rows = await h.walk(api.findings);
  assert.ok(
    rows.some((r) => r.label.startsWith("Bug: this line")),
    rows.map((r) => r.label).join("\n"),
  );
  assert.match((await api.status.refresh(true)).text, /gate fails/);
  assert.ok((await h.walk(api.threads)).some((r) => r.node.kind === "thread"));
});

test("no command runs, writes, resolves or posts", async ({ ui, api }) => {
  const before = h.read(store());
  const gh = h.read(join(h.root, "gh.log"));
  ui.answer(/./, "Run Review");
  ui.type("main", "9", "this finding is wrong because the value is kept");
  for (const command of [
    "verdict.reviewStaged",
    "verdict.reviewBranch",
    "verdict.reviewPullRequest",
    "verdict.fetchThreads",
  ]) {
    await vscode.commands.executeCommand(command);
  }
  const rows = await h.walk(api.findings);
  const finding = rows.find((r) => r.label.startsWith("Bug: this line")).node;
  for (const command of [
    "verdict.acceptFinding",
    "verdict.dismissFinding",
    "verdict.verifyFinding",
    "verdict.promoteFinding",
  ]) {
    await vscode.commands.executeCommand(command, finding);
  }
  const thread = (await h.walk(api.threads)).find(
    (r) => r.node.kind === "thread",
  ).node;
  await vscode.commands.executeCommand("verdict.resolveThread", thread);
  await vscode.commands.executeCommand(
    "verdict.internal.codeAction",
    api.sessions.list()[0].folder.uri.toString(),
    "verdict.accept",
    [
      {
        root: finding.row.root,
        bundle: finding.row.bundle,
        sig: finding.entry.finding.sig,
      },
    ],
  );
  assert.deepEqual(
    ui.seen.filter((d) => d.kind === "showWarningMessage"),
    [],
  );
  assert.equal(h.read(store()), before);
  assert.equal(h.size(h.file(".verdict", "kb.jsonl")), 0);
  assert.equal(h.read(join(h.root, "gh.log")), gh);
  assert.equal(
    h.size(h.file(".verdict", "state", "local-vscode-staged", "full.diff")),
    0,
  );
});

test("a fix patch previews, and nothing offers or applies it", async ({
  ui,
  api,
}) => {
  execFileSync("git", ["commit", "-q", "-m", "change"], { cwd: h.workspace });
  const base = await h.fixPatch("local-seeded", "new line", "kept line");
  ui.answer(/./, "Apply");
  const node = (await h.walk(api.findings)).find(
    (r) => r.node.kind === "finding" && r.node.row.bundle === "local-seeded",
  ).node;
  const tabs = await h.tabsDuring(() =>
    vscode.commands.executeCommand("verdict.previewFixPatch", node),
  );
  assert.ok(tabs.includes("Fix patch: local-seeded"), tabs.join("\n"));
  assert.equal(ui.find(/^Apply the fix patch/), undefined);
  // The server refuses the write too, whatever the editor offers.
  await assert.rejects(
    api.sessions.execute(node.session, "verdict.applyPatch", [
      { root: node.row.root, bundle: node.row.bundle },
    ]),
    /read-only-tool/,
  );
  assert.equal(
    (await vscode.workspace.openTextDocument(notes())).getText(),
    base,
  );
  assert.equal(h.read(h.file("notes.txt")), base);
});

test("a lens pack can still be tested", async () => {
  const pack = (...parts) => h.file(".verdict", "packs", "team", ...parts);
  mkdirSync(pack("rules"), { recursive: true });
  mkdirSync(pack("evals", "case"), { recursive: true });
  writeFileSync(
    pack("pack.json"),
    JSON.stringify({
      schema_version: "1",
      name: "acme/team",
      version: "1.0.0",
      severity: { s: "important" },
      rules: [{ id: "keep", severity: "s", globs: ["**/*.go"] }],
    }),
  );
  writeFileSync(pack("rules", "keep.md"), "Keep the value.\n");
  writeFileSync(
    pack("evals", "case", "diff.patch"),
    "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n",
  );
  writeFileSync(pack("evals", "case", "findings.json"), "[]");
  writeFileSync(pack("evals", "case", "expect.json"), '{"rules":["absent"]}');
  await vscode.commands.executeCommand(
    "verdict.testPack",
    vscode.Uri.file(pack("pack.json")),
  );
  const expect = vscode.Uri.file(pack("evals", "case", "expect.json"));
  await h.until("the failing case", () =>
    vscode.languages
      .getDiagnostics(expect)
      .some((d) => /unknown rule id absent/.test(d.message)),
  );
  // The route a server quick fix takes.
  writeFileSync(pack("evals", "case", "expect.json"), '{"rules":["gone"]}');
  await vscode.commands.executeCommand(
    "verdict.internal.codeAction",
    vscode.workspace.workspaceFolders[0].uri.toString(),
    "verdict.packTest",
    [{ uri: vscode.Uri.file(pack("pack.json")).toString() }],
  );
  await h.until("the quick fix's run", () =>
    vscode.languages
      .getDiagnostics(expect)
      .some((d) => /unknown rule id gone/.test(d.message)),
  );
});

test("the dashboard is read-only", async ({ api }) => {
  await vscode.commands.executeCommand("verdict.openDashboard");
  const port = await h.until("the server", () => api.dashboard.port());
  const frame = await h.until("the framed page", async () =>
    (await cdp.targets()).find((t) =>
      t.url.startsWith(`http://127.0.0.1:${port}/`),
    ),
  );
  const health = await h.until(
    "an authorized API call from the frame",
    async () => {
      const got = await cdp.evaluate(
        frame,
        "fetch('/v1/health').then(async r => r.status + ' ' + await r.text())",
      );
      return got?.startsWith("200 ") ? got : undefined;
    },
  );
  assert.match(health, /"read_only": ?true/);
  api.dashboard.close();
  assert.equal(
    h.read(join(h.root, "planted.log")),
    "",
    "a workspace binary ran",
  );
});

module.exports = tests;

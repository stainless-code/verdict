// Every feature of the extension, in the order an operator meets them.
const { execFileSync } = require("node:child_process");
const { join } = require("node:path");
const { mkdirSync, writeFileSync, rmSync } = require("node:fs");
const net = require("node:net");
const h = require("./harness.js");
const cdp = require("./cdp.js");

const { vscode, assert } = h;
const notes = () => vscode.Uri.file(h.file("notes.txt"));
const verdictDiagnostics = () =>
  vscode.languages
    .getDiagnostics(notes())
    .filter((d) => d.source === "verdict");
const staged = () => h.file(".verdict", "state", "local-vscode-staged");

const tests = [];
const test = (name, run) => tests.push({ name, run });

test("1. zero config: finds the binary, serves the folder, ignores the workspace", async ({
  api,
}) => {
  assert.equal(vscode.workspace.isTrusted, true);
  const sessions = api.sessions.list();
  assert.equal(sessions.length, 1, api.sessions.problem);
  assert.equal(sessions[0].bin, process.env.VV_VERDICT);
  assert.deepEqual(sessions[0].args, ["lsp", "--root", h.workspace]);
  assert.equal(
    h.read(join(h.root, "planted.log")),
    "",
    "a workspace binary ran",
  );
});

test("1. Verdict: Doctor shows verdict doctor", async () => {
  const lines = await vscode.commands.executeCommand("verdict.doctor");
  assert.ok(
    lines.some((l) => / git — /.test(l)),
    lines.join("\n"),
  );
});

test("4. declining the estimate starts nothing", async ({ ui }) => {
  await vscode.commands.executeCommand("verdict.reviewStaged");
  const dialog = ui.find(/^Run this review\?$/);
  assert.ok(dialog, JSON.stringify(ui.seen));
  assert.match(dialog.detail, /Files: 1 reviewed/);
  assert.match(dialog.detail, /Estimated cost: unknown/);
  assert.match(dialog.detail, /Agent: stub/);
  // The user setting is listed; the workspace's two opt-ins never apply.
  assert.match(
    dialog.detail,
    /Opted in by your settings: --allow-agent-tooling$/m,
  );
  assert.equal(
    h.size(join(staged(), "full.diff")),
    0,
    "a declined review built a bundle",
  );
});

test("4. canceling interrupts verdict and its agent", async ({ ui }) => {
  const slow = join(process.env.HOME, ".stub", "slow");
  const beats = join(process.env.HOME, ".stub", "beats");
  writeFileSync(slow, "");
  ui.answer(/^Run this review\?$/, "Run Review");
  const original = vscode.window.withProgress;
  vscode.window.withProgress = (options, task) => {
    if (!options.cancellable) return original(options, task);
    const source = new vscode.CancellationTokenSource();
    const running = task({ report: () => {} }, source.token);
    void h
      .until("the agent to start", () => h.size(beats) > 0)
      .then(() => source.cancel());
    return running;
  };
  try {
    await vscode.commands.executeCommand("verdict.reviewStaged");
  } finally {
    vscode.window.withProgress = original;
    rmSync(slow);
  }
  assert.ok(ui.find(/review canceled/), JSON.stringify(ui.seen));
  const after = h.size(beats);
  await new Promise((resolve) => setTimeout(resolve, 1500));
  assert.equal(h.size(beats), after, "the agent outlived the cancel");
  assert.equal(h.size(join(staged(), "findings.json")), 0);
});

test("4. a confirmed review of staged changes is fetched, run and recorded", async ({
  ui,
  api,
}) => {
  ui.answer(/^Run this review\?$/, "Run Review");
  await vscode.commands.executeCommand("verdict.reviewStaged");
  assert.deepEqual(
    ui.seen.filter((d) => d.kind === "showErrorMessage"),
    [],
  );
  assert.ok(ui.find(/review recorded/), JSON.stringify(ui.seen));
  await h.until("the new bundle's finding", async () => {
    const rows = await h.walk(api.findings);
    return rows.some((r) => r.label.startsWith("Bug: this line"));
  });
});

test("2. diagnostics, hover and quick fixes come from verdict lsp", async () => {
  await vscode.window.showTextDocument(
    await vscode.workspace.openTextDocument(notes()),
  );
  const diagnostic = await h.until("the diagnostic", () =>
    verdictDiagnostics().find((d) => d.message.includes("drops the value")),
  );
  assert.equal(diagnostic.range.start.line, 1);
  const hovers = await vscode.commands.executeCommand(
    "vscode.executeHoverProvider",
    notes(),
    diagnostic.range.start,
  );
  const card = hovers
    .flatMap((hover) => hover.contents.map((c) => c.value))
    .join("\n");
  assert.match(card, /drops the value/);
  const actions = await vscode.commands.executeCommand(
    "vscode.executeCodeActionProvider",
    notes(),
    diagnostic.range,
  );
  const titles = actions.map((a) => a.title);
  for (const kind of [
    /verdict: accept/,
    /verdict: dismiss .* false positive/,
  ]) {
    assert.ok(
      titles.some((t) => kind.test(t)),
      titles.join("\n"),
    );
  }
  // The server offers verify only for a finding with a check to run.
  assert.ok(!titles.some((t) => /verdict: verify/.test(t)), titles.join("\n"));
});

test("3. the tree is bundle, file, finding, filtered by verdict, and jumps to the line", async ({
  api,
}) => {
  const rows = await h.walk(api.findings);
  const finding = rows.find((r) => r.label.startsWith("Bug: this line"));
  const bundle = rows.find(
    (r) => r.node.kind === "bundle" && r.label === "local-vscode-staged",
  );
  assert.equal(bundle.item.description, "1 open");
  assert.ok(
    rows.some((r) => r.node.kind === "file" && r.label === "notes.txt"),
  );
  await vscode.commands.executeCommand(
    finding.item.command.command,
    ...finding.item.command.arguments,
  );
  assert.equal(
    vscode.window.activeTextEditor.document.uri.fsPath,
    h.file("notes.txt"),
  );
  assert.equal(vscode.window.activeTextEditor.selection.active.line, 1);

  const listed = async (filter) => {
    await api.findings.setFilter(filter);
    return (await h.walk(api.findings, bundle.node)).filter(
      (r) => r.node.kind === "finding",
    ).length;
  };
  assert.equal(await listed({ state: "open", severity: [] }), 1);
  assert.equal(await listed({ state: "triaged", severity: [] }), 0);
  assert.equal(await listed({ state: "all", severity: ["critical"] }), 0);
  assert.equal(await listed({ state: "all", severity: ["important"] }), 1);
  await api.findings.setFilter({ state: "all", severity: [] });
});

test("5. the status bar prints the gate and the spend, and opens the breakdown", async ({
  api,
}) => {
  const before = await api.status.refresh(true);
  assert.match(before.text, /Verdict: gate fails/);
  assert.match(before.text, /\$5\.00/);
  const picked = [];
  const original = vscode.window.showQuickPick;
  vscode.window.showQuickPick = (items) => {
    picked.push(...items.map((i) => i.label));
    return Promise.resolve(undefined);
  };
  try {
    await vscode.commands.executeCommand("verdict.showReadiness");
  } finally {
    vscode.window.showQuickPick = original;
  }
  assert.ok(
    picked.some((l) =>
      /^Gate \(--max-severity important\): gate fails$/.test(l),
    ),
    picked.join("\n"),
  );
  assert.ok(
    picked.some((l) => /findings: fail/.test(l)),
    picked.join("\n"),
  );
  assert.ok(
    picked.some((l) => /^Spend /.test(l)),
    picked.join("\n"),
  );
});

test("2. a quick fix triages through the server, and the views follow", async ({
  api,
}) => {
  const diagnostic = verdictDiagnostics()[0];
  const actions = await vscode.commands.executeCommand(
    "vscode.executeCodeActionProvider",
    notes(),
    diagnostic.range,
  );
  const accept = actions.find((a) => /verdict: accept/.test(a.title));
  await vscode.commands.executeCommand(
    accept.command.command,
    ...accept.command.arguments,
  );
  await h.until("the finding to read addressed", async () => {
    const rows = await h.walk(api.findings);
    return rows.some(
      (r) =>
        r.label.startsWith("Bug:") &&
        /^addressed/.test(String(r.item.description)),
    );
  });
  const readiness = await api.status.refresh(true);
  assert.ok(
    readiness.lines.some((l) => /findings: pass/.test(l)),
    readiness.lines.join("\n"),
  );
});

test("2. a branch review, then verify as a quick fix", async ({ ui }) => {
  const git = (...args) => execFileSync("git", args, { cwd: h.workspace });
  git("switch", "-q", "-c", "feature");
  git("commit", "-q", "-m", "change");
  ui.answer(/^Run this review\?$/, "Run Review");
  ui.type("main");
  await vscode.commands.executeCommand("verdict.reviewBranch");
  assert.deepEqual(
    ui.seen.filter((d) => d.kind === "showErrorMessage"),
    [],
  );
  const branch = h.file(".verdict", "state", "local-vscode-branch");
  const [finding] = JSON.parse(h.read(join(branch, "findings.json")));
  writeFileSync(
    join(branch, "patch.json"),
    JSON.stringify({
      findingSig: finding.sig,
      verifyCmd: "grep -q 'new line' notes.txt",
    }),
  );
  await vscode.window.showTextDocument(
    await vscode.workspace.openTextDocument(notes()),
  );
  await vscode.commands.executeCommand("verdict.refreshViews");
  const verify = await h.until("the verify quick fix", async () => {
    const diagnostic = verdictDiagnostics().find((d) =>
      d.message.includes("drops the value"),
    );
    if (!diagnostic) return undefined;
    const actions = await vscode.commands.executeCommand(
      "vscode.executeCodeActionProvider",
      notes(),
      diagnostic.range,
    );
    return actions.find((a) => /verdict: verify/.test(a.title));
  });
  await vscode.commands.executeCommand(
    verify.command.command,
    ...verify.command.arguments,
  );
  await h.until(
    "verify's receipt",
    () => h.size(join(branch, "verify-receipt.json")) > 0,
  );
});

test("6. review threads list, jump to the code, and resolve with verdict's reasons", async ({
  ui,
  api,
}) => {
  const threads = async () =>
    (await h.walk(api.threads)).filter((r) => r.node.kind === "thread");
  const listed = await threads();
  // The resolved thread is verdict's to leave out.
  assert.deepEqual(
    listed.map((r) => r.node.entry.thread.id),
    ["PRRT_kwDOacme", "PRRT_human", "PRRT_forged"],
  );
  const human = listed[1];
  await vscode.commands.executeCommand(
    human.item.command.command,
    ...human.item.command.arguments,
  );
  assert.equal(vscode.window.activeTextEditor.selection.active.line, 1);

  ui.answer(/^Resolve this thread on acme\/app #7\?$/, "Resolve");
  await vscode.commands.executeCommand("verdict.resolveThread", human.node);
  const refusal = ui.find(/not-verdict-authored/);
  assert.ok(refusal, JSON.stringify(ui.seen));
  assert.doesNotMatch(h.read(join(h.root, "gh.log")), /resolveReviewThread/);

  await vscode.commands.executeCommand("verdict.resolveThread", listed[0].node);
  assert.match(
    h.read(join(h.root, "gh.log")),
    /resolveReviewThread/,
    JSON.stringify(ui.seen),
  );
});

test("7. the dashboard is verdict serve in a webview, and stops with it", async ({
  api,
}) => {
  await vscode.commands.executeCommand("verdict.openDashboard");
  const port = await h.until("the server", () => api.dashboard.port());
  const frame = await h.until("the framed page", async () =>
    (await cdp.targets()).find((t) =>
      t.url.startsWith(`http://127.0.0.1:${port}/`),
    ),
  );
  // The session cookie the exchange set is what authorizes this request.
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
  assert.match(health, /"read_only": ?false/);
  await h.until("the dashboard to render the bundle", async () =>
    (await cdp.evaluate(frame, "document.body.innerText"))?.includes(
      "local-vscode-branch",
    ),
  );
  api.dashboard.close();
  await h.until(
    "the server to stop",
    () =>
      new Promise((resolve) => {
        const socket = net.connect(port, "127.0.0.1");
        socket.once("connect", () => {
          socket.destroy();
          resolve(false);
        });
        socket.once("error", () => resolve(true));
      }),
  );
  assert.equal(
    h.read(join(h.root, "planted.log")),
    "",
    "a workspace binary ran",
  );
});

test("4. a pull request review is posted only on a yes", async ({ ui }) => {
  const posted = join(h.root, "pr12", "posted.json");
  const review = async () => {
    ui.type("12");
    await vscode.commands.executeCommand("verdict.reviewPullRequest");
    assert.deepEqual(
      ui.seen.filter((d) => d.kind === "showErrorMessage"),
      [],
    );
  };
  ui.answer(/^Run this review\?$/, "Run Review");
  await review();
  const offer = ui.find(/^Post the review to acme\/app #12\?$/);
  assert.ok(offer, JSON.stringify(ui.seen));
  assert.match(offer.detail, /^1 finding\(s\), review event COMMENT\./);
  assert.ok(ui.find(/not posted/), JSON.stringify(ui.seen));
  assert.equal(h.size(posted), 0, "a declined post reached the host");

  ui.answer(/^Post the review to/, "Post Review");
  await review();
  assert.ok(ui.find(/^Verdict: posted\./), JSON.stringify(ui.seen));
  assert.equal(JSON.parse(h.read(posted)).event, "COMMENT");
});

const FIXED = "local-vscode-branch";
const patchDialog = /^Apply the fix patch to 1 file\?$/;
const findingIn = async (api, bundle) =>
  (await h.walk(api.findings)).find(
    (r) => r.node.kind === "finding" && r.node.row.bundle === bundle,
  ).node;

test("8. a fix patch opens in the diff view, and Discard changes nothing", async ({
  ui,
  api,
}) => {
  const base = await h.fixPatch(FIXED, "new line", "kept line");
  ui.answer(patchDialog, "Discard");
  const node = await findingIn(api, FIXED);
  const tabs = await h.tabsDuring(() =>
    vscode.commands.executeCommand("verdict.previewFixPatch", node),
  );
  assert.ok(tabs.includes(`Fix patch: ${FIXED}`), tabs.join("\n"));
  assert.ok(ui.find(patchDialog), JSON.stringify(ui.seen));
  const document = await vscode.workspace.openTextDocument(notes());
  assert.equal(document.getText(), base);
  assert.equal(h.read(h.file("notes.txt")), base);
});

test("8. Apply edits the buffer, and a moved file is refused", async ({
  ui,
  api,
}) => {
  const document = await vscode.workspace.openTextDocument(notes());
  const base = document.getText();
  const patched = base.replace("new line", "kept line");
  ui.answer(patchDialog, "Apply");
  const { row, session } = await findingIn(api, FIXED);
  // The route a server quick fix takes.
  await vscode.commands.executeCommand(
    "verdict.internal.codeAction",
    session.folder.uri.toString(),
    "verdict.applyPatch",
    [{ root: row.root, bundle: row.bundle }],
  );
  await h.until("the edit", () => document.getText() === patched);
  assert.equal(h.read(h.file("notes.txt")), base, "verdict wrote the file");

  const preview = async () =>
    vscode.commands.executeCommand(
      "verdict.previewFixPatch",
      await findingIn(api, FIXED),
    );
  await preview();
  assert.ok(
    ui.find(/cannot be applied: notes\.txt has unsaved changes/),
    JSON.stringify(ui.seen),
  );
  assert.ok(await document.save());
  const tabs = await h.tabsDuring(preview);
  assert.ok(tabs.includes(`Fix patch: ${FIXED}`), tabs.join("\n"));
  assert.ok(
    ui.find(/the fix patch is already applied/),
    JSON.stringify(ui.seen),
  );
  writeFileSync(h.file("notes.txt"), base);
});

test("8. Discard closes its own preview of two files, no other", async ({
  ui,
  api,
}) => {
  const git = (...args) =>
    execFileSync("git", args, { cwd: h.workspace, encoding: "utf8" });
  const base = h.read(h.file("notes.txt"));
  writeFileSync(h.file("notes.txt"), base.replace("new line", "kept line"));
  writeFileSync(h.file("extra.txt"), "more\n");
  git("add", "-N", "extra.txt");
  const patch = git(
    "diff",
    "--full-index",
    "--no-renames",
    "--src-prefix=a/",
    "--dst-prefix=b/",
    "--",
    "notes.txt",
    "extra.txt",
  );
  writeFileSync(h.file(".verdict", "state", FIXED, "fix.patch"), patch);
  writeFileSync(h.file("notes.txt"), base);
  git("reset", "-q", "--", "extra.txt");
  rmSync(h.file("extra.txt"));
  await h.reread(h.file("notes.txt"), base);
  await vscode.commands.executeCommand("workbench.action.closeAllEditors");
  // The editor appends a file count to a multi-file diff's label.
  const shown = () =>
    vscode.window.tabGroups.all
      .flatMap((group) => group.tabs)
      .filter((tab) => tab.label.startsWith(`Fix patch: ${FIXED}`));
  const preview = async () =>
    vscode.commands.executeCommand(
      "verdict.previewFixPatch",
      await findingIn(api, FIXED),
    );
  // Left unanswered, so it stays open; pinned, so the next one does not take
  // its place.
  await preview();
  assert.equal(shown().length, 1, JSON.stringify(ui.seen));
  await vscode.commands.executeCommand("workbench.action.keepEditor");
  const first = shown()[0].input.textDiffs.map((d) => d.modified.toString());
  assert.equal(first.length, 2);
  ui.answer(/^Apply the fix patch to 2 files\?$/, "Discard");
  await preview();
  await h.until("the second preview to close", () => shown().length === 1);
  assert.deepEqual(
    shown()[0].input.textDiffs.map((d) => d.modified.toString()),
    first,
  );
  await vscode.commands.executeCommand("workbench.action.closeAllEditors");
});

test("9. only an accepted finding is promoted, in the words typed", async ({
  ui,
  api,
}) => {
  const kb = h.file(".verdict", "kb.jsonl");
  const rule = "Keep every value the caller passed in.";
  ui.type(rule, "notes.txt", rule, "notes.txt");
  await vscode.commands.executeCommand(
    "verdict.promoteFinding",
    await findingIn(api, FIXED),
  );
  await h.until("the refusal", () => ui.find(/finding-unconfirmed/));
  assert.equal(h.size(kb), 0);
  await vscode.commands.executeCommand(
    "verdict.promoteFinding",
    await findingIn(api, "local-vscode-staged"),
  );
  await h.until("the rule", () => h.read(kb).includes(rule));
  assert.match(h.read(kb), /"provenance":"verdict finding [0-9a-f]{8} /);
});

test("10. a pack.json is checked against the schema, and its tests report on its files", async () => {
  const pack = (...parts) => h.file(".verdict", "packs", "team", ...parts);
  const manifest = {
    schema_version: "1",
    name: "acme/team",
    version: "1.0.0",
    severity: { s: "important" },
    rules: [{ id: "keep", severity: "s", globs: ["**/*.go"] }],
  };
  mkdirSync(pack("rules"), { recursive: true });
  mkdirSync(pack("evals", "case"), { recursive: true });
  writeFileSync(pack("rules", "keep.md"), "Keep the value.\n");
  writeFileSync(
    pack("evals", "case", "diff.patch"),
    "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n",
  );
  writeFileSync(pack("evals", "case", "findings.json"), "[]");
  writeFileSync(pack("evals", "case", "expect.json"), '{"rules":["absent"]}');
  writeFileSync(
    pack("pack.json"),
    JSON.stringify({ ...manifest, colour: "red" }, null, 2),
  );
  const uri = vscode.Uri.file(pack("pack.json"));
  const from = (target, source) =>
    vscode.languages.getDiagnostics(target).filter((d) => d.source === source);
  const editor = await vscode.window.showTextDocument(
    await vscode.workspace.openTextDocument(uri),
  );
  await h.until("the schema problem", () =>
    from(uri, "verdict pack").some((d) => /colour/.test(d.message)),
  );
  const { document } = editor;
  await editor.edit((edit) =>
    edit.replace(
      new vscode.Range(0, 0, document.lineCount, 0),
      JSON.stringify(manifest, null, 2),
    ),
  );
  assert.ok(await document.save());
  await h.until(
    "the problem to clear",
    () => from(uri, "verdict pack").length === 0,
  );

  await vscode.commands.executeCommand("verdict.testPack", uri);
  const expect = vscode.Uri.file(pack("evals", "case", "expect.json"));
  await h.until("the failing case", () =>
    from(expect, "verdict pack test").some((d) =>
      /unknown rule id absent/.test(d.message),
    ),
  );
});

module.exports = tests;

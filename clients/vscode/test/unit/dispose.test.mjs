// Nothing may start after the extension let go of it. The editor and the
// language client are stand-ins; the dashboard's server is a real process.
import { afterAll, beforeEach, describe, expect, mock, test } from "bun:test";
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { exported } from "./editor.mjs";

const root = mkdtempSync(join(tmpdir(), "vd-"));
afterAll(() => rmSync(root, { recursive: true, force: true }));

const pidFile = join(root, "pid");
const announce = join(root, "announce");
const bin = join(root, "verdict");
writeFileSync(
  bin,
  `#!${process.execPath}
const fs = require("node:fs");
fs.writeFileSync(${JSON.stringify(pidFile)}, String(process.pid));
const waiting = setInterval(() => {
  if (!fs.existsSync(${JSON.stringify(announce)})) return;
  clearInterval(waiting);
  process.stdout.write('{"data":{"url":"http://127.0.0.1:1234/?token=t"}}');
  setInterval(() => {}, 1000);
}, 10);
`,
);
chmodSync(bin, 0o755);

const folders = ["one", "two"].map((name) => {
  const path = join(root, name);
  mkdirSync(path);
  return { name, uri: { scheme: "file", fsPath: path, toString: () => path } };
});

let panels = [];
let errors = [];
let clients = [];

mock.module("vscode", () => ({
  ...exported,
  EventEmitter: class {
    event = () => ({ dispose() {} });
    fire() {}
    dispose() {}
  },
  CodeAction: class {},
  ViewColumn: { Active: -1 },
  window: {
    showErrorMessage: (message) => void errors.push(message),
    createWebviewPanel() {
      let closed = () => {};
      const panel = {
        webview: {},
        reveal() {},
        onDidDispose: (listener) => (closed = listener),
        dispose: () => closed(),
      };
      panels.push(panel);
      return panel;
    },
  },
  workspace: {
    isTrusted: true,
    workspaceFolders: folders,
    getConfiguration: () => ({
      get: (name, fallback) => (name === "path" ? bin : fallback),
    }),
  },
}));

mock.module("vscode-languageclient/node", () => ({
  CloseAction: {},
  ErrorAction: {},
  ExecuteCommandRequest: {},
  LanguageClient: class {
    initializeResult = {
      capabilities: {
        executeCommandProvider: { commands: ["verdict.findings"] },
      },
    };
    disposed = false;
    constructor() {
      clients.push(this);
    }
    start() {
      return new Promise((resolve) => (this.started = resolve));
    }
    async dispose() {
      this.disposed = true;
    }
  },
}));

const { Dashboard } = await import("../../src/dashboard.ts");
const { Sessions } = await import("../../src/sessions.ts");

const output = { info() {}, warn() {}, error() {} };

async function until(condition) {
  const deadline = Date.now() + 15_000;
  while (!condition()) {
    if (Date.now() > deadline) throw new Error("condition never held");
    await Bun.sleep(5);
  }
}

/** Waits for the restart, or for the client that should never be made. */
async function settledOrOver(restarted, count) {
  let settled = false;
  void restarted.then(() => (settled = true));
  await until(() => settled || clients.length > count);
}

const alive = (pid) => {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
};

beforeEach(() => {
  panels = [];
  errors = [];
  clients = [];
  rmSync(pidFile, { force: true });
  rmSync(announce, { force: true });
});

// The fake binary is a script Windows cannot execute by name.
describe.skipIf(process.platform === "win32")("Dashboard", () => {
  const dashboard = () =>
    new Dashboard(
      { current: () => ({ bin, folder: folders[0] }), problem: "" },
      output,
    );

  async function opening(subject) {
    const opened = subject.open();
    await until(
      () => existsSync(pidFile) && readFileSync(pidFile, "utf8") !== "",
    );
    return { opened, pid: Number(readFileSync(pidFile, "utf8")) };
  }

  for (const end of ["dispose", "close"]) {
    test(`${end} while serve is starting leaves no server or panel`, async () => {
      const subject = dashboard();
      const { opened, pid } = await opening(subject);
      subject[end]();
      writeFileSync(announce, "");
      await opened;
      expect(panels).toHaveLength(0);
      expect(errors).toEqual([]);
      await until(() => !alive(pid));
    });
  }

  test("a disposed dashboard starts nothing", async () => {
    const subject = dashboard();
    subject.dispose();
    writeFileSync(announce, "");
    await subject.open();
    expect(existsSync(pidFile)).toBe(false);
    expect(panels).toHaveLength(0);
  });

  test("it opens again after a start was closed", async () => {
    const subject = dashboard();
    const { opened } = await opening(subject);
    subject.close();
    writeFileSync(announce, "");
    await subject.open();
    await opened;
    expect(panels).toHaveLength(1);
    subject.dispose();
  });
});

describe.skipIf(process.platform === "win32")("Sessions", () => {
  test("dispose before a queued restart runs starts no server", async () => {
    const sessions = new Sessions(output);
    const restarted = sessions.restart();
    sessions.dispose();
    await settledOrOver(restarted, 0);
    expect(clients).toHaveLength(0);
  });

  test("a server still starting at dispose is stopped, and is the last", async () => {
    const sessions = new Sessions(output);
    const restarted = sessions.restart();
    await until(() => clients.length === 1);
    sessions.dispose();
    clients[0].started();
    await settledOrOver(restarted, 1);
    expect(clients).toHaveLength(1);
    expect(clients[0].disposed).toBe(true);
    expect(sessions.list()).toHaveLength(0);
  });

  test("shutdown returns only once a starting server is stopped", async () => {
    const sessions = new Sessions(output);
    void sessions.restart();
    await until(() => clients.length === 1);
    let done = false;
    const stopped = sessions.shutdown().then(() => (done = true));
    await Bun.sleep(20);
    expect(done).toBe(false);
    clients[0].started();
    await stopped;
    expect(clients[0].disposed).toBe(true);
  });
});

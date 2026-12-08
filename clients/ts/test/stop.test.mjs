import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const { stopProcess } = await import(join(HERE, "..", "dist", "stop.js"));

function fakeChild(state = {}) {
  const kills = [];
  return {
    pid: 4321,
    exitCode: null,
    signalCode: null,
    kills,
    kill: (...args) => kills.push(args),
    ...state,
  };
}

function fakeSpawner() {
  const calls = [];
  const killer = new EventEmitter();
  return {
    calls,
    killer,
    spawn: (...call) => {
      calls.push(call);
      return killer;
    },
  };
}

describe("stopProcess", () => {
  it("ends the whole tree on Windows with taskkill, no shell", () => {
    const child = fakeChild();
    const spawner = fakeSpawner();
    stopProcess(child, "SIGINT", {
      platform: "win32",
      env: { SystemRoot: "D:\\Win" },
      spawn: spawner.spawn,
    });
    assert.deepEqual(spawner.calls, [
      [
        "D:\\Win\\System32\\taskkill.exe",
        ["/PID", "4321", "/T", "/F"],
        { detached: true, stdio: "ignore", windowsHide: true },
      ],
    ]);
    // Ending verdict first would hide its children from taskkill.
    spawner.killer.emit("exit", 0);
    assert.deepEqual(child.kills, []);
  });

  for (const [name, event, value] of [
    ["cannot start", "error", new Error("ENOENT")],
    ["fails", "exit", 128],
  ]) {
    it(`still ends the process when taskkill ${name}`, () => {
      const child = fakeChild();
      const spawner = fakeSpawner();
      stopProcess(child, "SIGINT", {
        platform: "win32",
        env: {},
        spawn: spawner.spawn,
      });
      assert.equal(spawner.calls[0][0], "C:\\Windows\\System32\\taskkill.exe");
      spawner.killer.emit(event, value);
      assert.deepEqual(child.kills, [[]]);
    });
  }

  it("names no pid on Windows once the process is gone", () => {
    for (const state of [
      { exitCode: 0 },
      { signalCode: "SIGINT" },
      { pid: undefined },
    ]) {
      const spawner = fakeSpawner();
      stopProcess(fakeChild(state), "SIGINT", {
        platform: "win32",
        env: {},
        spawn: spawner.spawn,
      });
      assert.deepEqual(spawner.calls, []);
    }
  });

  it("sends the signal elsewhere, so verdict stops its own children", () => {
    for (const signal of ["SIGINT", "SIGKILL"]) {
      const child = fakeChild();
      const spawner = fakeSpawner();
      stopProcess(child, signal, { platform: "linux", spawn: spawner.spawn });
      assert.deepEqual(child.kills, [[signal]]);
      assert.deepEqual(spawner.calls, []);
    }
  });
});

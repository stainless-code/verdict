import { afterAll, describe, expect, test } from "bun:test";
import {
  chmodSync,
  mkdirSync,
  mkdtempSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";
import { findVerdict } from "../../src/binary.ts";

const root = realpathSync(mkdtempSync(join(tmpdir(), "vb-")));
afterAll(() => rmSync(root, { recursive: true, force: true }));

function executable(...parts) {
  const path = join(root, ...parts);
  mkdirSync(join(path, ".."), { recursive: true });
  writeFileSync(path, "#!/bin/sh\n");
  chmodSync(path, 0o755);
  return path;
}

const workspace = join(root, "repo");
const inside = executable("repo", "tools", "verdict");
const outside = executable("bin", "verdict");
const platform = `verdict-${process.platform}-${process.arch}`;
const local = executable(
  "repo",
  "node_modules",
  "@stainless-code",
  platform,
  "bin",
  "verdict",
);

const lookup = (over = {}) => ({
  setting: "",
  env: { PATH: join(root, "bin") },
  workspaceFolders: [workspace],
  trusted: true,
  useWorkspaceInstall: false,
  platform: process.platform,
  arch: process.arch,
  ...over,
});

describe.skipIf(process.platform === "win32")("findVerdict", () => {
  test("the setting wins over the environment and PATH", () => {
    const found = findVerdict(
      lookup({ setting: outside, env: { VERDICT_BIN: inside, PATH: "" } }),
    );
    expect(found).toEqual({ bin: outside, source: "verdict.path" });
  });

  test("VERDICT_BIN wins over PATH", () => {
    const other = executable("other", "verdict");
    expect(
      findVerdict(
        lookup({ env: { VERDICT_BIN: other, PATH: join(root, "bin") } }),
      ),
    ).toEqual({
      bin: other,
      source: "VERDICT_BIN",
    });
  });

  test("a named path that cannot run is refused, never replaced", () => {
    for (const setting of ["verdict", "./verdict", join(root, "nowhere")]) {
      expect(findVerdict(lookup({ setting }))).toHaveProperty("problem");
    }
  });

  test("Restricted Mode refuses a named path inside the workspace", () => {
    for (const over of [
      { setting: inside },
      { env: { VERDICT_BIN: inside } },
    ]) {
      expect(
        findVerdict(lookup({ ...over, trusted: false })).problem,
      ).toContain("inside the workspace");
    }
    expect(findVerdict(lookup({ setting: inside }))).toEqual({
      bin: inside,
      source: "verdict.path",
    });
  });

  test("a link into the workspace is the workspace's too", () => {
    mkdirSync(join(root, "linked"), { recursive: true });
    const link = join(root, "linked", "verdict");
    symlinkSync(inside, link);
    expect(
      findVerdict(lookup({ setting: link, trusted: false })),
    ).toHaveProperty("problem");
    expect(
      findVerdict(lookup({ env: { PATH: join(root, "linked") } })),
    ).toHaveProperty("problem");
  });

  test("PATH skips the workspace and relative entries in both modes", () => {
    const PATH = [
      join(workspace, "tools"),
      "tools",
      ".",
      join(root, "bin"),
    ].join(delimiter);
    for (const trusted of [true, false]) {
      expect(findVerdict(lookup({ env: { PATH }, trusted }))).toEqual({
        bin: outside,
        source: "PATH",
      });
    }
    expect(
      findVerdict(lookup({ env: { PATH: join(workspace, "tools") } })),
    ).toHaveProperty("problem");
  });

  test("a global npm install resolves to its platform binary", () => {
    const shim = executable(
      "npm",
      "lib",
      "node_modules",
      "@stainless-code",
      "verdict",
      "scripts",
      "npm-shim",
      "verdict.js",
    );
    const binary = executable(
      "npm",
      "lib",
      "node_modules",
      "@stainless-code",
      platform,
      "bin",
      "verdict",
    );
    mkdirSync(join(root, "npm", "bin"), { recursive: true });
    symlinkSync(shim, join(root, "npm", "bin", "verdict"));
    expect(
      findVerdict(lookup({ env: { PATH: join(root, "npm", "bin") } })),
    ).toEqual({
      bin: binary,
      source: "npm",
    });
  });

  test("the workspace's own package needs the opt-in and trust", () => {
    expect(findVerdict(lookup())).toEqual({ bin: outside, source: "PATH" });
    expect(findVerdict(lookup({ useWorkspaceInstall: true }))).toEqual({
      bin: local,
      source: "workspace install",
    });
    expect(
      findVerdict(lookup({ useWorkspaceInstall: true, trusted: false })),
    ).toEqual({
      bin: outside,
      source: "PATH",
    });
  });

  test("nothing found says how to install, and downloads nothing", () => {
    expect(findVerdict(lookup({ env: { PATH: "" } })).problem).toContain(
      "npm i -g @stainless-code/verdict",
    );
  });
});

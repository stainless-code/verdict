// Finding the binary is the one decision that runs code, so it never takes a
// workspace's word for it. Nothing here downloads anything.
import { accessSync, constants, realpathSync, statSync } from "node:fs";
import { createRequire } from "node:module";
import { delimiter, isAbsolute, join, relative, sep } from "node:path";
import { PLATFORM_PACKAGES } from "../../ts/src/platforms.gen.js";

export interface Lookup {
  setting: string;
  env: NodeJS.ProcessEnv;
  workspaceFolders: string[];
  trusted: boolean;
  useWorkspaceInstall: boolean;
  platform: NodeJS.Platform;
  arch: string;
}

export type Source =
  "verdict.path" | "VERDICT_BIN" | "workspace install" | "npm" | "PATH";

export type Found = { bin: string; source: Source } | { problem: string };

export function findVerdict(lookup: Lookup): Found {
  if (lookup.setting !== "") {
    return named(lookup, lookup.setting, "verdict.path");
  }
  const fromEnv = lookup.env["VERDICT_BIN"];
  if (fromEnv) return named(lookup, fromEnv, "VERDICT_BIN");
  return installed(lookup) ?? onPath(lookup) ?? { problem: notFound(lookup) };
}

// A path the operator named is used or refused, never quietly replaced.
function named(lookup: Lookup, path: string, source: Source): Found {
  if (!isAbsolute(path)) {
    return { problem: `${source} must be an absolute path, got "${path}"` };
  }
  if (!lookup.trusted && inWorkspace(lookup, path)) {
    return {
      problem: `${source} points inside the workspace, which Restricted Mode never runs`,
    };
  }
  if (!runnable(path)) {
    return { problem: `${source} is not an executable file: ${path}` };
  }
  return { bin: path, source };
}

// A branch under review can change a workspace's node_modules, so its package
// is used only when the operator asked for it, in a trusted workspace.
function installed(lookup: Lookup): Found | undefined {
  if (!lookup.trusted || !lookup.useWorkspaceInstall) return undefined;
  for (const folder of lookup.workspaceFolders) {
    const bin = platformBinary(lookup, join(folder, "package.json"));
    if (bin) return { bin, source: "workspace install" };
  }
  return undefined;
}

// Implicit lookups skip the workspace in both modes, and relative PATH entries,
// which resolve against whatever directory the process happens to be in.
function onPath(lookup: Lookup): Found | undefined {
  const windows = lookup.platform === "win32";
  for (const dir of (lookup.env["PATH"] ?? "").split(delimiter)) {
    if (!isAbsolute(dir)) continue;
    const candidate = join(dir, windows ? "verdict.exe" : "verdict");
    if (runnable(candidate) && !inWorkspace(lookup, candidate)) {
      return fromCandidate(lookup, candidate);
    }
    const bin = windows ? windowsNpm(lookup, dir) : undefined;
    if (bin) return { bin, source: "npm" };
  }
  return undefined;
}

// A global npm install puts a script on PATH; running the platform package's
// binary instead needs no Node in the editor's environment.
function fromCandidate(lookup: Lookup, candidate: string): Found {
  const real = realpathSync(candidate);
  if (real.endsWith(join("scripts", "npm-shim", "verdict.js"))) {
    const bin = platformBinary(lookup, real);
    if (bin && !inWorkspace(lookup, bin)) return { bin, source: "npm" };
  }
  return { bin: candidate, source: "PATH" };
}

// npm on Windows writes verdict.cmd, which cannot run without a shell.
function windowsNpm(lookup: Lookup, dir: string): string | undefined {
  const shim = join(
    dir,
    "node_modules",
    "@stainless-code",
    "verdict",
    "scripts",
    "npm-shim",
    "verdict.js",
  );
  const bin = platformBinary(lookup, shim);
  return bin && !inWorkspace(lookup, bin) ? bin : undefined;
}

function platformBinary(lookup: Lookup, from: string): string | undefined {
  const pkg = PLATFORM_PACKAGES[`${lookup.platform}-${lookup.arch}`];
  if (pkg === undefined) return undefined;
  for (const sub of ["bin/verdict", "bin/verdict.exe"]) {
    try {
      return createRequire(from).resolve(`${pkg}/${sub}`);
    } catch {
      // Not installed here.
    }
  }
  return undefined;
}

function runnable(path: string): boolean {
  try {
    accessSync(path, constants.X_OK);
    return statSync(path).isFile();
  } catch {
    return false;
  }
}

// Inside by either spelling: a link in the workspace and a link into it are
// both the workspace's to control.
function inWorkspace(lookup: Lookup, path: string): boolean {
  const spellings = [path, resolved(path)];
  return lookup.workspaceFolders.some((folder) =>
    [folder, resolved(folder)].some((root) =>
      spellings.some((candidate) => within(root, candidate)),
    ),
  );
}

function resolved(path: string): string {
  try {
    return realpathSync.native(path);
  } catch {
    return path;
  }
}

function within(root: string, path: string): boolean {
  const rel = relative(root, path);
  return rel !== ".." && !rel.startsWith(`..${sep}`) && !isAbsolute(rel);
}

function notFound(lookup: Lookup): string {
  return (
    `no verdict binary for ${lookup.platform}-${lookup.arch}: install it ` +
    "(npm i -g @stainless-code/verdict) or set verdict.path"
  );
}

#!/usr/bin/env node
"use strict";

const { spawnSync } = require("node:child_process");

const REPAIR = "npm i -g @stainless-code/verdict@latest";
const PACKAGES = require("./platforms.gen.json");

function refuse(code, detail) {
  process.stderr.write(`verdict: ${code}: ${detail}\nrepair: ${REPAIR}\n`);
  process.exit(1);
}

function resolvePair() {
  const key = `${process.platform}-${process.arch}`;
  const pkg = PACKAGES[key];
  if (pkg === undefined) {
    refuse("unsupported-platform", `no binary ships for ${key}`);
  }
  for (const sub of [`${pkg}/bin/verdict`, `${pkg}/bin/verdict.exe`]) {
    try {
      return require.resolve(sub);
    } catch {}
  }
  refuse(
    "missing-platform-binary",
    `optional dependency ${pkg} is not installed for ${key}`,
  );
}

function main() {
  const child = spawnSync(resolvePair(), process.argv.slice(2), {
    stdio: "inherit",
  });
  if (child.error) {
    refuse("spawn-failed", child.error.message);
  }
  process.exit(child.status ?? 1);
}

main();

// Packages the .vsix from a staged copy, so the tracked manifest is never
// rewritten: the extension's version is the verdict release's.
import { execFileSync, spawnSync } from "node:child_process";
import {
  copyFileSync,
  mkdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const stage = join(root, ".package");
const version = JSON.parse(
  readFileSync(join(root, "..", "..", "package.json"), "utf8"),
).version;
const out = resolve(process.argv[2] ?? root, `verdict-${version}.vsix`);

execFileSync("bun", ["run", "build"], { cwd: root, stdio: "inherit" });

rmSync(stage, { recursive: true, force: true });
const manifest = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
const { scripts, dependencies, devDependencies, overrides, ...shipped } =
  manifest;
for (const file of manifest.files) {
  mkdirSync(dirname(join(stage, file)), { recursive: true });
  const from = ["LICENSE", "CHANGELOG.md"].includes(file)
    ? join(root, "..", "..", file)
    : join(root, file);
  copyFileSync(from, join(stage, file));
}
writeFileSync(
  join(stage, "package.json"),
  `${JSON.stringify({ ...shipped, version }, null, 2)}\n`,
);

const vsce = spawnSync(
  join(root, "node_modules", ".bin", "vsce"),
  ["package", "--no-dependencies", "--out", out],
  { cwd: stage, encoding: "utf8", shell: process.platform === "win32" },
);
const log = `${vsce.stdout ?? ""}${vsce.stderr ?? ""}`;
process.stdout.write(log);
rmSync(stage, { recursive: true, force: true });
if (vsce.status !== 0 || /\bWARNING\b/.test(log)) {
  rmSync(out, { force: true });
  console.error("package: vsce failed or warned");
  process.exit(1);
}

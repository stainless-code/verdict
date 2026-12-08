// Runs the end-to-end suite in a real VS Code against a real verdict binary,
// once trusted and once in Restricted Mode.
//
//   VERDICT_BIN           the binary under test (default: ../../bin/verdict)
//   VSCODE_TEST_VERSION   VS Code builds, comma separated (default: the floor
//                         engines.vscode names)
//   VSCODE_TEST_CACHE     where builds are kept, outside the repository
//   VERDICT_VSCODE_E2E_HOST=1  launch on macOS anyway
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, rmSync } from "node:fs";
import { createServer } from "node:net";
import { homedir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { downloadAndUnzipVSCode } from "@vscode/test-electron";
import { fixture } from "./fixture.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const extension = resolve(here, "..", "..");
const repository = resolve(extension, "..", "..");
const verdict = resolve(
  process.env.VERDICT_BIN || join(repository, "bin", "verdict"),
);
const floor = JSON.parse(
  readFileSync(join(extension, "package.json"), "utf8"),
).engines.vscode.replace(/^\^/, "");
const versions = (process.env.VSCODE_TEST_VERSION || floor).split(",");
const cachePath =
  process.env.VSCODE_TEST_CACHE ||
  join(homedir(), ".cache", "verdict-vscode-test");
const scenarios = (process.env.VV_SCENARIOS || "trusted,restricted").split(",");
const LAUNCH_TIMEOUT_MS = 12 * 60 * 1000;

// On macOS a test launch can stop on a system permission dialog until someone
// answers it.
if (
  process.platform === "darwin" &&
  process.env.VERDICT_VSCODE_E2E_HOST !== "1"
) {
  console.error(
    "e2e: run the e2e suite in CI or a Linux container (VERDICT_VSCODE_E2E_HOST=1 launches here anyway)",
  );
  process.exit(1);
}
if (!existsSync(verdict)) {
  console.error(`e2e: no verdict binary at ${verdict} (run make build)`);
  process.exit(1);
}
if (!existsSync(join(extension, "dist", "extension.js"))) {
  console.error("e2e: dist/extension.js is missing (run bun run build)");
  process.exit(1);
}

function freePort() {
  return new Promise((done) => {
    const server = createServer();
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address();
      server.close(() => done(port));
    });
  });
}

function unfinished(path) {
  if (!existsSync(path)) return "the suite wrote no results";
  const { total, results } = JSON.parse(readFileSync(path, "utf8"));
  for (const { name, error } of results) {
    console.log(error ? `FAIL ${name}\n${error}` : `ok ${name}`);
  }
  const passed = results.filter((r) => !r.error).length;
  console.log(`${passed}/${total} passed`);
  return total > 0 && passed === total
    ? ""
    : `${total - passed} of ${total} did not pass`;
}

// Not test-electron's runTests, which always disables Workspace Trust.
function launch(executable, args) {
  return new Promise((done, fail) => {
    const editor = spawn(executable, args, { stdio: "inherit" });
    const timer = setTimeout(() => editor.kill("SIGKILL"), LAUNCH_TIMEOUT_MS);
    editor.once("error", fail);
    editor.once("exit", (code, signal) => {
      clearTimeout(timer);
      if (code === 0) done();
      else fail(new Error(`the editor exited ${code ?? signal}`));
    });
  });
}

// The download needs the directory's parents to exist.
mkdirSync(cachePath, { recursive: true });
const original = { ...process.env };
let failed = false;
for (const version of versions) {
  // Downloaded with the caller's environment, run with the fixture's.
  const vscodeExecutablePath = await downloadAndUnzipVSCode({
    version,
    cachePath,
  });
  for (const scenario of scenarios) {
    const restricted = scenario === "restricted";
    const world = fixture({
      repository,
      verdict,
      restricted,
      cache: cachePath,
    });
    const port = await freePort();
    console.log(`\n=== VS Code ${version}, ${scenario} ===`);
    for (const name of Object.keys(process.env)) delete process.env[name];
    Object.assign(process.env, world.env, { VV_CDP_PORT: String(port) });
    try {
      await launch(vscodeExecutablePath, [
        world.workspace,
        `--user-data-dir=${world.userData}`,
        `--extensions-dir=${world.extensions}`,
        `--extensionDevelopmentPath=${extension}`,
        `--extensionTestsPath=${join(here, "suite", "index.js")}`,
        "--disable-extensions",
        // Never a desktop keyring.
        "--password-store=basic",
        // A login shell's PATH would replace the fixture's.
        "--force-disable-user-env",
        "--skip-welcome",
        "--skip-release-notes",
        "--disable-updates",
        "--no-cached-data",
        "--disable-gpu",
        "--disable-gpu-sandbox",
        "--no-sandbox",
        `--remote-debugging-port=${port}`,
        ...(restricted ? [] : ["--disable-workspace-trust"]),
      ]);
    } catch (error) {
      console.error(`e2e: ${scenario} failed: ${error.message ?? error}`);
      failed = true;
    } finally {
      for (const name of Object.keys(process.env)) delete process.env[name];
      Object.assign(process.env, original);
      // The editor can exit 0 without having finished the suite, so only the
      // suite's own record of every test passing counts.
      const problem = unfinished(join(world.root, "results.json"));
      if (problem) {
        console.error(`e2e: ${scenario}: ${problem}`);
        failed = true;
      }
      for (const dir of [world.root, world.cache]) {
        rmSync(dir, { recursive: true, force: true, maxRetries: 5 });
      }
    }
  }
}
process.exit(failed ? 1 : 0);

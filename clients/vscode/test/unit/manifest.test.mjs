// The promises that live in the manifest and the source tree.
import { expect, test } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

const root = join(import.meta.dir, "..", "..");
const manifest = JSON.parse(readFileSync(join(root, "package.json"), "utf8"));
const sources = readdirSync(join(root, "src")).map((name) => [
  name,
  readFileSync(join(root, "src", name), "utf8"),
]);

test("a workspace can set no setting", () => {
  const settings = Object.entries(
    manifest.contributes.configuration.properties,
  );
  expect(settings.length).toBeGreaterThan(0);
  for (const [name, schema] of settings) {
    expect([name, schema.scope]).toEqual([name, "machine"]);
  }
});

test("Restricted Mode is declared limited", () => {
  expect(manifest.capabilities.untrustedWorkspaces.supported).toBe("limited");
});

test("a remote window runs it beside the workspace and its binary", () => {
  expect(manifest.extensionKind).toEqual(["workspace"]);
});

test("every command that runs or writes is gated on verdict.canWrite", () => {
  const gated = manifest.contributes.commands
    .filter((c) => c.enablement === "verdict.canWrite")
    .map((c) => c.command.replace("verdict.", ""));
  expect(gated.sort()).toEqual([
    "acceptFinding",
    "dismissFinding",
    "fetchThreads",
    "promoteFinding",
    "resolveThread",
    "reviewBranch",
    "reviewPullRequest",
    "reviewStaged",
    "verifyFinding",
  ]);
});

test("the extension opens no connection and sends no telemetry", () => {
  const network =
    /from "node:(http|https|http2|net|tls|dgram|dns)"|\bfetch\(|\bWebSocket\b|createTelemetryLogger|XMLHttpRequest/;
  for (const [name, text] of sources) {
    expect([name, network.exec(text)?.[0]]).toEqual([name, undefined]);
  }
});

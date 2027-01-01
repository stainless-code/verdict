import { expect, test } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";

import { NOTES } from "./notes";
import { toReleases } from "./releases";

const folder = join(import.meta.dirname, "../../content/changelog");
const entries = readdirSync(folder).map((file) => {
  const source = readFileSync(join(folder, file), "utf8");
  const [, head = "", ...body] = source.split(/^---$/mu);
  return {
    source,
    body: body.join("---"),
    data: Bun.YAML.parse(head) as { changelog: { version: string } },
  };
});
const releases = toReleases(entries);

test("every page of a release is there, sorted by number", () => {
  expect(releases).toHaveLength(entries.length);
  const versions = releases.map(({ version }) => version);
  expect(versions.indexOf("0.10.0")).toBeLessThan(versions.indexOf("0.9.1"));
});

test("a note belongs to a release, and says what its page says", () => {
  for (const [version, { before, hole }] of Object.entries(NOTES)) {
    const release = releases.find((one) => one.version === version);
    const entry = entries.find(
      ({ data }) => data.changelog.version === version,
    );
    expect(release, version).toBeDefined();
    if (before) expect(release!.work, version).toBeDefined();
    if (hole) {
      expect(entry!.source).toContain(hole.notice);
      expect(entry!.source).toContain(`from ${hole.from} to ${hole.to}`);
    }
  }
});

test("a security notice on a page is in the notes, too", () => {
  for (const { source, data } of entries)
    expect(NOTES[data.changelog.version]?.hole !== undefined).toBe(
      source.includes("/security/advisories/"),
    );
});

test("what to look at isn't counted as a change", () => {
  const release = releases.find(({ version }) => version === "0.10.1")!;
  expect(release.points).toHaveLength(3);
  expect(release.work).toContain("/changelog/0-10-1#");
});

test("the changelog names each version that the page about updating has", () => {
  const page = readFileSync(join(folder, "../reference/updating.mdx"), "utf8");
  const found = [...page.matchAll(/^## (\d+\.\d+)(\.\d+)?:/gmu)];
  expect(found.length).toBeGreaterThan(5);
  for (const [, minor = "", patch = ".0"] of found) {
    const release = releases.find(({ version }) => version === minor + patch);
    expect(release?.work ?? release?.hole, minor + patch).toBeDefined();
  }
});

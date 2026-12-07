import { readFileSync, readdirSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";

// The manual states the pre-1.0 stability rule once, for every surface, so none
// carries a tag of its own. This runs in the docs build because that job runs on
// every pull request, a docs-only one included.
const repoRoot = fileURLToPath(new URL("../../..", import.meta.url));
const roots = ["pkg", "clients", "apps/docs/content", "apps/docs/pages"];
const installed = new Set(["node_modules", "dist"]);

const files = (dir: string): string[] =>
  readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) {
      return installed.has(entry.name) ? [] : files(path);
    }
    return [path];
  });

const tagged = (file: string): string[] =>
  readFileSync(file, "utf8")
    .split("\n")
    .flatMap((line, index) =>
      /experimental/iu.test(line)
        ? [
            `  ${relative(repoRoot, file).split(sep).join("/")}:${index + 1}: ${line.trim()}`,
          ]
        : [],
    );

const found = roots
  .flatMap((root) => files(join(repoRoot, root)))
  .flatMap(tagged);
if (found.length > 0) {
  console.error(
    [
      "surface labels: a surface is tagged experimental.",
      ...found,
      "",
      'Drop the tag. Where a reader needs the rule, link to "Stability before 1.0"',
      "in docs/manual.md.",
    ].join("\n"),
  );
  process.exit(1);
}
console.log(`surface labels: none in ${roots.join(", ")}.`);

import { readFileSync, readdirSync, statSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";

// The manual states one pre-1.0 stability rule for every surface, so none is
// tagged experimental and none is called stable or frozen. This runs in the docs
// build because that job runs on every pull request, a docs-only one included.
const repoRoot = fileURLToPath(new URL("../../..", import.meta.url));
const surfaces = ["pkg", "clients", "apps/docs/content", "apps/docs/pages"];
const installed = new Set(["node_modules", "dist"]);

// A phrase may wrap, in prose or in a comment.
const gap = String.raw`[\s/*]+`;
const promise = "(?:stable|frozen|fixed)";
const subject =
  "(?:contract|API|envelope|schemas?|surface|interface|exit codes?)";
const claim = new RegExp(
  [
    String.raw`\b${promise}${gap}${subject}\b`,
    String.raw`\b${subject}${gap}(?:is|are|stays?|remains?)${gap}${promise}\b`,
  ].join("|"),
  "giu",
);

// The manual is read for claims only: it calls another tool's commands
// experimental.
const checks = [
  { pattern: /experimental/giu, roots: surfaces },
  { pattern: claim, roots: [...surfaces, "README.md", "docs/manual.md"] },
];

const files = (path: string): string[] => {
  if (!statSync(path).isDirectory()) {
    return [path];
  }
  return readdirSync(path)
    .filter((name) => !installed.has(name))
    .flatMap((name) => files(join(path, name)));
};

const matches = (file: string, pattern: RegExp): string[] => {
  const text = readFileSync(file, "utf8");
  return [...text.matchAll(pattern)].map((match) => {
    const line = text.slice(0, match.index).split("\n").length;
    const where = relative(repoRoot, file).split(sep).join("/");
    return `  ${where}:${line}: ${match[0].replace(/\s+/gu, " ")}`;
  });
};

const found = checks.flatMap(({ pattern, roots }) =>
  roots
    .flatMap((root) => files(join(repoRoot, root)))
    .flatMap((file) => matches(file, pattern)),
);
if (found.length > 0) {
  console.error(
    [
      "surface labels: a surface is tagged experimental, or called stable or frozen.",
      ...found,
      "",
      "Say it is documented or versioned. Where a reader needs the rule, link to",
      '"Stability before 1.0" in docs/manual.md.',
    ].join("\n"),
  );
  process.exit(1);
}
console.log("surface labels: no surface is tagged or promised.");

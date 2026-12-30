/**
 * Some marks say how a block of commands is tried (`apps/examples/pages.ts`), or which part
 * of a page is generated. They say nothing to a reader, so they go from every Markdown file
 * of the built site.
 */
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const MARKS = /\{\/\* (?:(?:shop|not run): [^*]+|help|end) \*\/\}\n+/gu;

const dist = join(import.meta.dirname, "../dist");
let changed = 0;
for (const file of new Bun.Glob("**/*.{md,mdx,txt}").scanSync(dist)) {
  const path = join(dist, file);
  const before = readFileSync(path, "utf8");
  const after = before.replaceAll(MARKS, "");
  if (after === before) continue;
  writeFileSync(path, after);
  changed += 1;
}
if (changed === 0) throw new Error("write-markdown: found no marks");
console.log(`write-markdown: ${changed} files`);

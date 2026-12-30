/**
 * Runs the commands of every page of the docs, and compares what they print with what the
 * page says. With the path of a page, it runs only that one; with `--show`, it prints
 * everything. With `--write`, it fills the blocks that hold a question mark.
 */
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { difference, excerpt, stepsOf } from "./pages";
import { openWorkshop } from "./workshop";
import type { Workshop } from "./workshop";

const content = join(import.meta.dirname, "../docs/content");
const show = process.argv.includes("--show");
const write = process.argv.includes("--write");
const asked = process.argv.slice(2).filter((word) => !word.startsWith("--"));

interface Report {
  ran: number;
  skipped: number;
  problems: string[];
}

async function tryPage(file: string): Promise<Report> {
  const report: Report = { ran: 0, skipped: 0, problems: [] };
  let shop: Workshop | undefined;
  try {
    for (const step of stepsOf(readFileSync(join(content, file), "utf8"))) {
      if (step.kind === "skipped") {
        report.skipped += 1;
        continue;
      }
      if (step.kind === "shop") {
        shop?.close();
        shop = await openWorkshop(step.name);
        continue;
      }
      if (!shop) throw new Error("a page starts with {/* shop: … */}");
      if (step.kind === "file") {
        shop.write(step.name, step.text);
        continue;
      }
      const { exit, output } = await shop.run(step.command);
      report.ran += 1;
      if (show) console.log(`$ ${step.command}\n${output}\n[exit ${exit}]\n`);
      if (step.printed === undefined) {
        if (exit !== 0) {
          report.problems.push(
            `"${step.command}" ends with ${exit}: ${output}`,
          );
        }
        continue;
      }
      if (write && step.printed.startsWith("?")) {
        const path = join(content, file);
        const block = (text: string): string => `\`\`\`text\n${text}\n\`\`\``;
        writeFileSync(
          path,
          readFileSync(path, "utf8").replace(block(step.printed), () =>
            block(excerpt(step.printed!, output)),
          ),
        );
        continue;
      }
      const line = difference(step.printed, output);
      if (line !== undefined) {
        report.problems.push(
          `"${step.command}" doesn't print: ${line}\n--- it printed\n${output}\n---`,
        );
      }
    }
  } catch (error) {
    report.problems.push(
      error instanceof Error ? error.message : String(error),
    );
  } finally {
    shop?.close();
  }
  return report;
}

const files = readdirSync(content, { recursive: true, encoding: "utf8" })
  .filter((file) => file.endsWith(".mdx"))
  .filter(
    (file) => asked.length === 0 || asked.some((path) => file.startsWith(path)),
  )
  .filter(
    (file) =>
      !readFileSync(join(content, file), "utf8").includes("{/* stub */}"),
  );
if (files.length === 0) throw new Error("run: no such page");

/** Each review starts four sandboxes. Four pages at a time leave room for other work. */
const AT_ONCE = 4;
const reports: Report[] = [];
const waiting = files.map((file, index) => ({ file, index }));
await Promise.all(
  Array.from({ length: AT_ONCE }, async () => {
    for (let next = waiting.shift(); next; next = waiting.shift()) {
      reports[next.index] = await tryPage(next.file);
    }
  }),
);
const problems = files.flatMap((file, index) =>
  reports[index]!.problems.map((problem) => `${file}: ${problem}`),
);
if (problems.length > 0) {
  console.error(problems.join("\n"));
  process.exit(1);
}
const sum = (key: "ran" | "skipped"): number =>
  reports.reduce((all, report) => all + report[key], 0);
console.log(
  `run: ${files.length} pages, ${sum("ran")} blocks as they stand there, ${sum("skipped")} not run`,
);

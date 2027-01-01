/**
 * Asks the released Verdict what it says to each review on the home page, under each rule,
 * and keeps the answers for the page. With `--check`, it fails when one is different.
 */
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { openWorkshop, REPO, REVIEWS } from "./workshop";

export const RULES = ["critical", "important", "informational"] as const;
const FILE = join(import.meta.dirname, "../docs/pages/_home/answers.json");

interface Envelope {
  data: {
    passed: boolean;
    dimensions: { id: string; status: string; detail: string }[];
  };
}

const answers = Object.fromEntries(
  await Promise.all(
    REVIEWS.map(async (review) => {
      const shop = await openWorkshop(review);
      try {
        const byRule = await Promise.all(
          RULES.map(async (rule) => {
            const { exit, output } = await shop.run(
              `verdict gate ${REPO} local-work --max-severity ${rule} --json 2>/dev/null`,
            );
            const { data } = JSON.parse(output) as Envelope;
            const checks = data.dimensions.map(({ id, status, detail }) => ({
              id,
              status,
              detail,
            }));
            return [rule, { passed: data.passed, exit, checks }];
          }),
        );
        return [review, Object.fromEntries(byRule)];
      } finally {
        shop.close();
      }
    }),
  ),
);

const text = `${JSON.stringify(answers, null, 2)}\n`;
if (!process.argv.includes("--check")) {
  writeFileSync(FILE, text);
  console.log(`scenes: ${REVIEWS.length} reviews, ${RULES.length} rules`);
} else if (text === readFileSync(FILE, "utf8")) {
  console.log("scenes: the answers are the ones of the released version");
} else {
  console.error(
    "scenes: Verdict answers differently now. Run `bun run scenes`",
  );
  process.exit(1);
}

import { readFileSync } from "node:fs";
import { join } from "node:path";

/**
 * The released Verdict that the pages describe, from `package.json`. For a new release,
 * change it there: `write:reference` then brings it to every page that names it.
 */
export const version: string = JSON.parse(
  readFileSync(join(import.meta.dirname, "../package.json"), "utf8"),
).devDependencies["@stainless-code/verdict"];

const NUMBER = String.raw`\d+\.\d+\.\d+`;
/** Where a page names it, with a group before the number and one after it. */
export const places: Readonly<Record<string, readonly RegExp[]>> = {
  "agents/run-verdict": [new RegExp(`(receipt v)${NUMBER}(\\))`, "u")],
  "reference/action": [
    new RegExp(`(uses: stainless-code/verdict@v)${NUMBER}()`, "u"),
    new RegExp(
      `(uses: stainless-code/verdict/setup-verdict@v)${NUMBER}()`,
      "u",
    ),
    new RegExp(`( {10}version: )${NUMBER}()`, "u"),
    new RegExp(`(\\n {6}version: )${NUMBER}()`, "u"),
  ],
  "reference/commands": [new RegExp(`(These pages describe )${NUMBER}()`, "u")],
  "reference/commands/skill": [new RegExp(`(receipt v)${NUMBER}(\\))`, "u")],
  "reference/errors": [
    new RegExp("(Write it like `--version )" + NUMBER + "(`)", "u"),
  ],
  "reference/updating": [
    new RegExp(`(npm i -g @stainless-code/verdict@)${NUMBER}()`, "u"),
  ],
  "review/every-pull-request": [
    new RegExp(
      "(`VERDICT_VERSION`, for example with `v)" + NUMBER + "(`)",
      "u",
    ),
  ],
  "start/install": [
    new RegExp(
      `(verdict --version\\n\`\`\`\\n\\n\`\`\`text\\n)${NUMBER}(\\n)`,
      "u",
    ),
  ],
};

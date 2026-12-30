/**
 * Writes what `verdict <command> --help` says into the page of each command, between its
 * two marks. The words around it are written by hand. With `--check`, it fails when a page
 * says something else than the released program, or when a command has no page.
 */
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { verdict } from "../../examples/released";
import { commands, pageOf } from "../navigation";

const PART = /(\{\/\* written: help \*\/\}\n)[\s\S]*?(\{\/\* end \*\/\})/u;
const folder = join(import.meta.dirname, "../content/reference/commands");
const check = process.argv.includes("--check");
const problems: string[] = [];

const help = (...words: string[]): string => {
  const { stderr, stdout } = Bun.spawnSync([verdict(), ...words, "--help"], {
    env: { HOME: "/nowhere", NO_COLOR: "1" },
  });
  return `${stdout}${stderr}`.trimEnd();
};

/** The commands that the program offers, from its first line. */
const offered = help()
  .split("\n", 1)[0]!
  .replace(/^usage: verdict | \[opts\]$/gu, "")
  .split("|");
for (const name of offered.filter((name) => !commands.includes(name))) {
  problems.push(`${name} isn't in navigation.ts`);
}
for (const name of commands.filter((name) => !offered.includes(name))) {
  problems.push(`${name} isn't a command`);
}

/** Two spaces in front of everything say nothing on a page. */
const dedent = (text: string): string => {
  const by = Math.min(
    ...text
      .split("\n")
      .filter(Boolean)
      .map((line) => /^ */u.exec(line)![0].length),
  );
  return text
    .split("\n")
    .map((line) => line.slice(by))
    .join("\n");
};

for (const name of commands) {
  const file = join(folder, `${pageOf(name)}.mdx`);
  if (!existsSync(file)) {
    problems.push(`${name} has no page`);
    continue;
  }
  const before = readFileSync(file, "utf8");
  if (!PART.test(before)) problems.push(`${name}: the marks are missing`);
  const text = `\`\`\`text\n${dedent(help(name))}\n\`\`\``;
  const after = before.replace(
    PART,
    (_, start: string, end: string) => `${start}\n${text}\n\n${end}`,
  );
  if (after === before) continue;
  if (check) problems.push(`${name} is out of date: run write:reference`);
  else writeFileSync(file, after);
}

if (problems.length > 0) {
  console.error(problems.map((line) => `write-commands: ${line}`).join("\n"));
  process.exit(1);
}
console.log(`write-commands: ${commands.length} commands`);

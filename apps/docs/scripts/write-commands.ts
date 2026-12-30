/**
 * Writes what `verdict <command> --help` says into the page of each command, between its
 * two marks. The words around it are written by hand. With `--check`, it fails when a page
 * says something else than the released program, or when a command has no page.
 */
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { verdict } from "../../examples/released";
import { commands, pageOf } from "../navigation";
import { commandsOf, groups } from "./commands";

const PARTS = {
  facts: /(\{\/\* written: facts \*\/\}\n)[\s\S]*?(\{\/\* end \*\/\})/u,
  help: /(\{\/\* written: help \*\/\}\n)[\s\S]*?(\{\/\* end \*\/\})/u,
  list: /(\{\/\* written: list \*\/\}\n)[\s\S]*?(\{\/\* end \*\/\})/u,
};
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

/** Puts the texts between their marks. */
function put(
  name: string,
  file: string,
  texts: Partial<Record<keyof typeof PARTS, string>>,
): void {
  if (!existsSync(file)) {
    problems.push(`${name} has no page`);
    return;
  }
  const before = readFileSync(file, "utf8");
  let after = before;
  for (const [part, text] of Object.entries(texts)) {
    const mark = PARTS[part as keyof typeof PARTS];
    if (!mark.test(after)) problems.push(`${name}: no marks for "${part}"`);
    after = after.replace(
      mark,
      (_, start: string, end: string) => `${start}\n${text}\n\n${end}`,
    );
  }
  if (after === before) return;
  if (check) problems.push(`${name} is out of date: run write:reference`);
  else writeFileSync(file, after);
}

const listed = groups.flatMap(({ commands: of }) => Object.keys(of));
if (listed.join(" ") !== commands.join(" "))
  problems.push("commands.ts and navigation.ts have different lists");

for (const name of commands) {
  const about = commandsOf[name];
  if (!about) continue;
  put(name, join(folder, `${pageOf(name)}.mdx`), {
    facts: `| At a glance | \`${name}\` |
| --- | --- |
| It writes | ${about.writes} |
| It goes online | ${about.online} |
| It starts your agent | ${about.agent} |`,
    help: `\`\`\`text\n${dedent(help(name))}\n\`\`\``,
  });
}
put("the list", `${folder}.mdx`, {
  list: groups
    .map(
      ({ commands: of, label }) => `## ${label}

| Command | What it does |
| --- | --- |
${Object.entries(of)
  .map(
    ([name, { does }]) =>
      `| [\`${name}\`](/reference/commands/${pageOf(name)}) | ${does} |`,
  )
  .join("\n")}`,
    )
    .join("\n\n"),
});

if (problems.length > 0) {
  console.error(problems.map((line) => `write-commands: ${line}`).join("\n"));
  process.exit(1);
}
console.log(`write-commands: ${commands.length} commands`);

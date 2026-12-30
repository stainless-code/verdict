/**
 * Writes the pages of the reference that say what the source says: errors, settings, the
 * GitHub Action, and the schemas. The words for keys and files are in `settings.ts` and
 * `files.ts`, and this fails when a name is missing there, or when there is one too many.
 * With `--check`, it fails when a page says something else than the source.
 */
import { readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { product } from "../product";
import { actions, groups as files } from "./files";
import { personal, repository, variables } from "./settings";
import type { Setting } from "./settings";

const repo = join(import.meta.dirname, "../../..");
const read = (path: string): string => readFileSync(join(repo, path), "utf8");
const check = process.argv.includes("--check");
const problems: string[] = [];

/** Puts a text between two marks of a page. */
function put(page: string, part: string, text: string): void {
  const path = join(import.meta.dirname, "../content/reference", `${page}.mdx`);
  const before = readFileSync(path, "utf8");
  const mark = new RegExp(
    `(\\{/\\* written: ${part} \\*/\\}\\n)[\\s\\S]*?(\\{/\\* end \\*/\\})`,
    "u",
  );
  if (!mark.test(before)) problems.push(`${page}: no marks for "${part}"`);
  const after = before.replace(
    mark,
    (_, start: string, end: string) => `${start}\n${text}\n\n${end}`,
  );
  if (after === before) return;
  if (check) problems.push(`${page} is out of date: run write:reference`);
  else writeFileSync(path, after);
}

function compare(what: string, here: string[], there: string[]): void {
  for (const name of there.filter((name) => !here.includes(name)))
    problems.push(`${what}: ${name} has no words`);
  for (const name of here.filter((name) => !there.includes(name)))
    problems.push(`${what}: ${name} isn't in the source`);
}

/* Errors */

/** Where a page of the site explains what the text of the repository links to. */
const PAGES: Record<string, string> = {
  "docs/manual.md#what-a-review-agents-model-can-run":
    "/agents#what-does-the-consent-mean",
  "docs/manual.md#tooling-an-agent-starts-by-itself":
    "/agents#what-does-the-consent-mean",
  "docs/manual.md#unix-sockets-and-kernel-keyrings-linux": "/concepts/sandbox",
  "docs/manual.md#credentials-created-during-a-launch-linux":
    "/concepts/sandbox",
  "extensions.md": "/build/extensions",
};

/** Plain text: outside of code, `<` and `{` would be markup on a page. */
const plain = (text: string): string =>
  text
    .split(/(`[^`]+`)/u)
    .map((part, index) =>
      index % 2 === 1 ? part : part.replaceAll(/[<{]/gu, String.raw`\$&`),
    )
    .join("");

/** A pair of dashes becomes brackets, and a single one a semicolon. */
const withoutDashes = (text: string): string =>
  text.replaceAll(/ — ([^—.]+) — /gu, " ($1) ").replaceAll(/ — /gu, "; ");

const begin = (text: string): string =>
  text.replace(/^[a-z]/u, (letter) => letter.toUpperCase());

function textOf(paragraphs: string): string {
  return withoutDashes(plain(paragraphs)).replaceAll(
    /\]\(([^)]+)\)/gu,
    (_, link: string) => {
      if (link.startsWith("#")) return `](${link})`;
      const page = PAGES[link.replace(`${product.repository}/blob/main/`, "")];
      if (!page) problems.push(`errors: which page is ${link}?`);
      return `](${page})`;
    },
  );
}

const entries = read("docs/troubleshooting.md")
  .split(/\n(?=##+ )/u)
  .flatMap((entry) => {
    const [, code, rest = ""] =
      /^## `([a-z-]+)`(?: \(data outcome\))?\n([\s\S]+)$/u.exec(entry) ?? [];
    if (!code) return [];
    const [cause = "", ...fix] = rest.trim().split(/\nFix: /u);
    if (!cause.startsWith("Cause: ") || fix.length === 0)
      problems.push(`errors: ${code} has no cause or no fix`);
    return [
      {
        cause: textOf(begin(cause.slice("Cause: ".length).trim())),
        code,
        fix: textOf(begin(fix.join("\n\n").trim())),
      },
    ];
  })
  .toSorted((a, b) => (a.code < b.code ? -1 : 1));
/** Two that are an answer and no error, and one whose name is a constant in the source. */
const APART = ["condition-unmet", "wait-timeout", "provider-unknown"];
compare(
  "errors",
  entries.map(({ code }) => code).filter((code) => !APART.includes(code)),
  [
    ...read("internal/core/refusalcodes.go")
      .split("var refusalCodes")[1]!
      .split("\n}")[0]!
      .matchAll(/^\t"([a-z-]+)",$/gmu),
  ].map(([, code = ""]) => code),
);
put(
  "errors",
  "errors",
  [...Map.groupBy(entries, ({ code }) => code[0]!)]
    .map(
      ([letter, group]) =>
        `## ${letter.toUpperCase()}\n\n${group
          .map(
            ({ cause, code, fix }) =>
              `### \`${code}\`\n\n${cause}\n\n**What to do:** ${fix}`,
          )
          .join("\n\n")}`,
    )
    .join("\n\n"),
);

/* Settings */

interface Schema {
  $ref?: string;
  $defs?: Record<string, Schema>;
  additionalProperties?: Schema | boolean;
  items?: Schema;
  properties?: Record<string, Schema>;
}
const schema = JSON.parse(read("schemas/config.schema.json")) as Schema;

/** All keys of the schema. The ones of a scope that are the same as above count once. */
function keysOf(part: Schema, path: string): string[] {
  const name = part.$ref?.split("/").at(-1);
  const real = name ? schema.$defs![name]! : part;
  if (path === "scopes[].defaults" || path === "scopes[].requirements")
    return [path];
  const inner = [
    ...Object.entries(real.properties ?? {}).map(
      ([key, value]) => [value, path ? `${path}.${key}` : key] as const,
    ),
    ...(real.items?.$ref ? [[real.items, `${path}[]`] as const] : []),
    ...(typeof real.additionalProperties === "object"
      ? [[real.additionalProperties, `${path}.*`] as const]
      : []),
  ];
  // An object with keys of its own needs no line, a list or a free object does.
  const own = path && !real.properties ? [path] : [];
  return [...own, ...inner.flatMap(([value, at]) => keysOf(value, at))];
}
const namesOf = (groups: readonly { keys: object }[]): string[] =>
  groups.flatMap(({ keys }) => Object.keys(keys));
compare("config.json", namesOf(repository), keysOf(schema, ""));

/** The words of a list in the source of Go. */
const listIn = (path: string, start: string): string[] => {
  const text = read(path).split(start)[1]?.split("}")[0];
  if (text === undefined) throw new Error(`write-reference: no ${start}`);
  return [...text.matchAll(/"(\w+)"/gu)].map(([, word = ""]) => word);
};
const fields = "internal/config/fields.go";
const [publish = ""] =
  /case "footer".+:/u.exec(read("internal/cli/publish.go")) ?? [];
compare("settings.json", namesOf(personal), [
  "review",
  "extensions",
  "packs",
  ...listIn(fields, "personalSpendFields   = ").map((key) => `spend.${key}`),
  ...listIn(fields, "personalPrivacyFields = ").map((key) => `privacy.${key}`),
  ...listIn(fields, "personalSandboxFields = ").map((key) => `sandbox.${key}`),
  // These two have their names in constants.
  "sandbox.review_unix_sockets",
  "sandbox.verify_unix_sockets",
  ...listIn(fields, "personalAgentFields").map((key) => `agents.*.${key}`),
  "output.format",
  "layout.compact",
  "color.mode",
  ...[...publish.matchAll(/"(\w+)"/gu)]
    .map(([, key = ""]) => key)
    .filter((key) => key !== "diagrams")
    .map((key) => `publish.${key}`),
  "publish.diagrams.structural",
  "publish.diagrams.anchored",
]);

/** Variables of the system and of other tools say nothing about Verdict. */
const OF_VERDICT = /^(?:REVIEW|VERDICT|FORGEJO|BITBUCKET|AZURE)_/u;
compare(
  "variables",
  namesOf(variables),
  listIn("cmd/verdict/main.go", "keys := []string{").filter((name) =>
    OF_VERDICT.test(name),
  ),
);

/** The defaults that the program was tested with, from the table of the manual. */
for (const [, key = "", value = ""] of read("docs/manual.md").matchAll(
  /^\| [^|]+\| (defaults\.[\w.]+) +\| (\S+) +\|$/gmu,
)) {
  const here = repository.flatMap(({ keys }) => keys[key] ?? [])[0]?.without;
  if ((here ?? "unset") !== value)
    problems.push(`${key} is ${value}, and the page says ${here}`);
}

const table = (head: string[], rows: string[][]): string =>
  [head, head.map(() => "---"), ...rows]
    .map((cells) => `| ${cells.join(" | ")} |`)
    .join("\n");
const settings = (
  groups: readonly {
    label: string;
    about?: string;
    keys: Record<string, Setting>;
  }[],
): string =>
  groups
    .map(({ about, keys, label }) =>
      [
        `### ${/^[a-z_]+$/u.test(label) ? `\`${label}\`` : label}`,
        ...(about ? [about] : []),
        // Two columns: on a phone, a third one would be out of view.
        table(
          ["Key", "What it does"],
          Object.entries(keys).map(([key, { does, value, without }]) => [
            `\`${key.startsWith(`${label}.`) ? key.slice(label.length + 1) : key}\``,
            `${does} **Value:** ${value}.${without ? ` **Without it:** ${without}.` : ""}`,
          ]),
        ),
      ].join("\n\n"),
    )
    .join("\n\n");
put("settings", "repository", settings(repository));
put("settings", "personal", settings(personal));
put(
  "settings",
  "variables",
  variables
    .map(({ about, keys, label }) =>
      [
        `### ${label}`,
        ...(about ? [about] : []),
        table(
          ["Variable", "What it sets"],
          Object.entries(keys).map(([name, does]) => [`\`${name}\``, does]),
        ),
      ].join("\n\n"),
    )
    .join("\n\n"),
);

/* The GitHub Action */

interface Action {
  inputs: Record<string, { default?: string; required?: boolean }>;
  outputs: Record<string, unknown>;
}
for (const [part, path] of [
  ["action", "action.yml"],
  ["setup", "setup-verdict/action.yml"],
] as const) {
  const { inputs, outputs } = Bun.YAML.parse(read(path)) as Action;
  const words = actions[part];
  compare(path, Object.keys(words.inputs), Object.keys(inputs));
  compare(path, Object.keys(words.outputs), Object.keys(outputs));
  const without = (name: string): string => {
    const { default: value, required } = inputs[name] ?? {};
    if (required) return "**Has to be there.**";
    return value ? `**Without it:** \`${value}\`.` : "";
  };
  put(
    "action",
    part,
    [
      table(
        ["Input", "What it is"],
        Object.entries(words.inputs).map(([name, is]) => [
          `\`${name}\``,
          `${is}. ${without(name)}`,
        ]),
      ),
      table(
        ["Output", "What it is"],
        Object.entries(words.outputs).map(([name, is]) => [
          `\`${name}\``,
          `${is}.`,
        ]),
      ),
    ].join("\n\n"),
  );
}

/* Schemas */

compare(
  "schemas",
  files.flatMap(({ schemas }) => Object.keys(schemas)),
  readdirSync(join(repo, "schemas")).flatMap((file) =>
    file.endsWith(".schema.json") ? [file.replace(".schema.json", "")] : [],
  ),
);
put(
  "schemas",
  "schemas",
  files
    .map(
      ({ about, label, schemas }) =>
        `## ${label}\n\n${about}\n\n${table(
          ["File", "What is in it"],
          Object.entries(schemas).map(([name, { by, file, holds }]) => [
            file,
            `${holds}. **Written by:** ${by}. [Schema](${product.repository}/blob/main/schemas/${name}.schema.json)`,
          ]),
        )}`,
    )
    .join("\n\n"),
);

if (problems.length > 0) {
  console.error(problems.map((line) => `write-reference: ${line}`).join("\n"));
  process.exit(1);
}
console.log(
  `write-reference: ${entries.length} errors, ${namesOf(repository).length + namesOf(personal).length} keys, ${namesOf(variables).length} variables, ${files.flatMap(({ schemas }) => Object.keys(schemas)).length} schemas`,
);

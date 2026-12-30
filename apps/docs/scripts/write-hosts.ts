/**
 * Writes what Verdict can do on each code host, from the table in its source, into the page
 * about hosts. With `--check`, it fails when the page says something else.
 */
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const HOSTS = [
  ["GitHub", "GitHub", "github"],
  ["GitLab", "GitLab", "gitlab"],
  ["Forgejo", "Forgejo", "forgejo"],
  ["Bitbucket", "Bitbucket", "bitbucket"],
  ["Azure", "Azure DevOps", "azure-devops"],
  ["GitCafe", "GitCafe", undefined],
] as const;
const CAN = [
  ["Fetch", "Get a pull request"],
  ["Post", "Post a review"],
  ["InlineAnchors", "Comment on a line"],
  ["Approve", "Approve"],
  ["RequestChanges", "Ask for changes"],
  ["ThreadReply", "Answer comments"],
  ["ThreadResolution", "Close comments"],
  ["Ready", "Ask whether it is ready"],
  ["Calibrate", "Compare with what happened"],
] as const;

const source = readFileSync(
  join(import.meta.dirname, "../../../internal/core/hostcaps.go"),
  "utf8",
);
const can = new Map(
  HOSTS.map(([key]) => {
    const entry = new RegExp(`\\tprovider${key}: \\{([\\s\\S]*?)\\},\\n`, "u");
    const text = entry.exec(source)?.[1];
    if (!text) throw new Error(`write-hosts: ${key} isn't in hostcaps.go`);
    return [key, new Set(/\w+(?=: true)/gu[Symbol.match](text))];
  }),
);
const known = source.split("type HostCapabilities struct")[1]!;
for (const [field] of CAN) {
  if (!new RegExp(`\\t${field} +bool`, "u").test(known)) {
    throw new Error(`write-hosts: ${field} isn't a capability`);
  }
}

const row = (cells: readonly string[]): string => `| ${cells.join(" | ")} |`;
const text = [
  row([
    "What",
    ...HOSTS.map(([, name, page]) =>
      page ? `[${name}](/hosts/${page})` : name,
    ),
  ]),
  row(["---", ...HOSTS.map(() => "---")]),
  ...CAN.map(([field, label]) =>
    row([
      label,
      ...HOSTS.map(([key]) => (can.get(key)!.has(field) ? "Yes" : "No")),
    ]),
  ),
].join("\n");

const page = join(import.meta.dirname, "../content/hosts/index.mdx");
const before = readFileSync(page, "utf8");
const after = before.replace(
  /(\{\/\* written: hosts \*\/\}\n)[\s\S]*?(\{\/\* end \*\/\})/u,
  (_, start: string, end: string) => `${start}\n${text}\n\n${end}`,
);
if (!after.includes(text)) throw new Error("write-hosts: no marks");
if (after !== before && process.argv.includes("--check")) {
  console.error("write-hosts: the page is out of date: run write:reference");
  process.exit(1);
}
writeFileSync(page, after);
console.log(`write-hosts: ${HOSTS.length} hosts`);

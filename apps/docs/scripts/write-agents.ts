/**
 * Asks the released Verdict which agents it knows, what each of them needs before it may
 * review, and how to install it, and writes the answer into the page about agents. With
 * `--check`, it fails when the page says something else.
 */
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import { openWorkshop } from "../../examples/workshop";

/** How the agents write their names. The program only has the short ones. */
const NAMES: Record<string, string> = {
  claude: "Claude Code",
  continue: "Continue",
  kilo: "Kilo Code",
  kode: "Kode",
  neovate: "Neovate Code",
  opencode: "OpenCode",
  pi: "pi",
  qwen: "Qwen Code",
  vibe: "Mistral Vibe",
};
const CONSENTS = [
  "",
  "--allow-agent-tooling",
  "--allow-agent-shell",
  "--allow-agent-shell --allow-agent-tooling",
] as const;
type Consent = (typeof CONSENTS)[number];

const page = join(import.meta.dirname, "../content/agents/index.mdx");
const shop = await openWorkshop("change");
const say = async (command: string): Promise<string> =>
  (await shop.run(command)).output;

await say("git add cart.js && verdict fetch-local acme/shop w --staged");
// A folder with what Verdict itself needs and no agent: neither a stand-in, nor one that is
// installed on this computer. So every agent that may start is one that isn't installed.
await say(
  `only="$(dirname "$(command -v verdict)")/only" && mkdir "$only" && for tool in git sh bwrap sandbox-exec; do ln -s "$(command -v "$tool" || echo /nowhere)" "$only/$tool"; done`,
);
const run = (agent: string, consent = ""): Promise<string> =>
  say(
    `PATH="$(dirname "$(command -v verdict)")/only" "$(command -v verdict)" run acme/shop local-w --agent ${agent} ${consent}`,
  );
const known = /known: ([^;]+);/u
  .exec(await run("nobody"))![1]!
  .split(", ")
  .toSorted();
const linux = /ports; ([a-z, ]+) and your\s/u
  .exec((await say("verdict run --help")).replaceAll(/\s+/gu, " "))![1]!
  .split(/, (?:and )?/u);

const agents = await Promise.all(
  known.map(async (agent) => {
    let needs: Consent | undefined;
    for (const consent of CONSENTS) {
      if ((await run(agent, consent)).includes("is not installed")) {
        needs = consent;
        break;
      }
    }
    if (needs === undefined) throw new Error(`${agent} never starts`);
    const file = await say(
      `verdict init --ci github --agent ${agent} --key-secret KEY --print`,
    );
    const install = /^ +# {3}(\S.*)$/mu.exec(file)?.[1] ?? "";
    return { agent, needs, install };
  }),
);
shop.close();

const named = (agent: string): string => {
  const name = NAMES[agent];
  if (!name) throw new Error(`write-agents: how is ${agent} written?`);
  // A name in two lines makes the row higher and says nothing.
  return name.replaceAll(" ", "\u00A0");
};
const listOf = (consent: Consent): string =>
  agents
    .filter(({ needs }) => needs === consent)
    .map(({ agent }) => `\`${agent}\``)
    .join(", ");

const text = `| Agent | \`--agent\` | On Linux | Install it |
| --- | --- | --- | --- |
${agents
  .filter(({ needs }) => needs === "")
  .map(
    ({ agent, install }) =>
      `| ${named(agent)} | \`${agent}\` | ${linux.includes(agent) ? "Yes" : "Not\u00A0tested"} | \`${install.replaceAll("|", "\\|")}\` |`,
  )
  .join("\n")}

The other ${agents.filter(({ needs }) => needs !== "").length} need your consent, each time:

| What they need | Agents |
| --- | --- |
| \`--allow-agent-tooling\` | ${listOf("--allow-agent-tooling")} |
| \`--allow-agent-shell\` | ${listOf("--allow-agent-shell")} |
| Both | ${listOf("--allow-agent-shell --allow-agent-tooling")} |`;

const before = readFileSync(page, "utf8");
const after = before.replace(
  /(\{\/\* written: agents \*\/\}\n)[\s\S]*?(\{\/\* end \*\/\})/u,
  (_, start: string, end: string) => `${start}\n${text}\n\n${end}`,
);
if (!after.includes(text)) throw new Error("write-agents: no marks");
if (after !== before && process.argv.includes("--check")) {
  console.error("write-agents: the page is out of date: run write:reference");
  process.exit(1);
}
writeFileSync(page, after);
console.log(
  `write-agents: ${agents.length} agents, ${agents.filter(({ needs }) => needs === "").length} without consent`,
);

/**
 * What the commands on a page say. In a page of the docs, code blocks are a story that can
 * be run from top to bottom in the shop of `workshop.ts`:
 *
 *     {/* shop: change *\/}     starts again, in that situation
 *     ```js title="cart.js"    is written into the file
 *     ```sh                    is run
 *     ```text                  is what the block before it printed. `…` on a line of its
 *                              own stands for lines that are left out. Right after a
 *                              situation, it is what the gate says about it
 *     ```text                  with `?` in it is filled by `run.ts --write`, and with
 *     ? gate:|exit             `? pattern` only by the lines that match
 *     {/* written: help *\/}   a generated part, up to {/* end *\/}
 *     {/* not run: posts *\/}  the next block isn't run, for one of four reasons
 */
export const REASONS = ["account", "installs", "system", "posts"] as const;

/** The question of almost every page. */
export const GATE =
  "verdict gate acme/shop local-work --max-severity important";

export type Step =
  | { kind: "shop"; name: string }
  | { kind: "file"; name: string; text: string }
  | { kind: "run"; command: string; printed?: string }
  | { kind: "skipped"; reason: string; command: string };

const PART =
  /\{\/\* (shop|not run): ([^*]+?) \*\/\}|^( *)```(\w+)([^\n]*)\n([\s\S]*?)^\3```$/gmu;

export function stepsOf(source: string): Step[] {
  const page = source.replaceAll(
    /\{\/\* written: \w+ \*\/\}[\s\S]*?\{\/\* end \*\/\}/gu,
    "",
  );
  const steps: Step[] = [];
  let reason: string | undefined;
  for (const match of page.matchAll(PART)) {
    const [, mark, value = "", indent = "", language, meta = "", inner = ""] =
      match;
    if (mark === "shop") {
      steps.push({ kind: "shop", name: value });
      continue;
    }
    if (mark === "not run") {
      if (!(REASONS as readonly string[]).includes(value)) {
        throw new Error(`"not run: ${value}" is none of ${REASONS.join(", ")}`);
      }
      reason = value;
      continue;
    }
    const text = inner
      .replaceAll(new RegExp(`^${indent}`, "gmu"), "")
      .trimEnd();
    const file = /title="([^"]+)"/u.exec(meta)?.[1];
    const last = steps.at(-1);
    if (reason !== undefined) {
      steps.push({ kind: "skipped", reason, command: text });
      reason = undefined;
    } else if (file) {
      steps.push({ kind: "file", name: file, text: `${text}\n` });
    } else if (language === "sh") {
      steps.push({ kind: "run", command: text });
    } else if (language === "text") {
      if (last?.kind === "run") {
        if (last.printed !== undefined) {
          throw new Error(`printed twice: ${text.slice(0, 60)}`);
        }
        last.printed = text;
      } else if (last?.kind === "shop") {
        steps.push({ kind: "run", command: GATE, printed: text });
      } else if (last?.kind !== "skipped") {
        throw new Error(`nothing printed this: ${text.slice(0, 60)}`);
      }
    } else {
      throw new Error(
        `a ${language} block that isn't run and has no file name`,
      );
    }
  }
  return steps;
}

/** What a block that starts with `?` asks for: all lines, or the ones that match. */
export function excerpt(wish: string, output: string): string {
  const pattern = wish.replace(/^\?\s*/u, "");
  if (!pattern) return output;
  const wanted = new RegExp(pattern, "u");
  const kept: string[] = [];
  for (const line of output.split("\n")) {
    if (wanted.test(line)) kept.push(line.trimEnd());
    else if (kept.at(-1) !== "…") kept.push("…");
  }
  if (kept.every((line) => line === "…")) {
    throw new Error(`nothing printed ${pattern}: ${output}`);
  }
  return kept.join("\n");
}

/** Times, ids and folders are different in every run, and so is who of two ends first. */
const same = (line: string): string =>
  line
    .replaceAll(/\d{4}-\d\d-\d\dT[\d:.]+Z(?:-\d+-\d+)?/gu, "<time>")
    .replaceAll(/\bmtd: \d{4}-\d\d\b/gu, "mtd: <month>")
    .replaceAll(/\d{8}t\d{6}z(?:-[0-9a-f]+)?/giu, "<time>")
    // One commit in a thousand has no digit in its short id, and looks like a word.
    .replaceAll(
      /(?<=\bHEAD |\bhead=|\bbacktest \w+ |\()[0-9a-f]{7}\b|\b[0-9a-f]{7}(?=\.\.HEAD)/gu,
      "<id>",
    )
    .replaceAll(/\b(?=[0-9a-f]*\d)[0-9a-f]{7,64}\b/gu, "<id>")
    .replaceAll(/\b\d+(?:\.\d+)?m?s\b/gu, "<duration>")
    .replaceAll(/\bbody chars: \d+/gu, "body chars: <some>")
    .replaceAll(/\bx-(finder|cross)-[12]\b/gu, "x-$1-<1 or 2>")
    .replaceAll(/\/\S*verdict-shop-\w+/gu, "<folder>")
    .trimEnd();

/** The first line of a page that wasn't printed there, or nothing. */
export function difference(shown: string, output: string): string | undefined {
  if (shown.trim() === "…") return "nothing but …";
  const lines = output.split("\n").map(same);
  let at = 0;
  let isLoose = false;
  for (const line of shown.split("\n")) {
    if (line.trim() === "…") {
      isLoose = true;
      continue;
    }
    const found = isLoose ? lines.indexOf(same(line), at) : at;
    if (found === -1 || lines[found] !== same(line)) return line;
    at = found + 1;
    isLoose = false;
  }
  return isLoose || at === lines.length ? undefined : `(more: ${lines[at]})`;
}

/** Files that a command may write, because nobody has one with that name already. */
const NEW_FILE = /^(?:issue|item|findings|SHOP)-[\w-]+\.md$/u;

/**
 * What a command would do to a project of the reader's own, when it is pasted there: a
 * block may not overwrite, stage, commit or delete anything that it doesn't name.
 */
export function harmOf(command: string): string[] {
  const harm: string[] = [];
  /** A folder that the block has made itself may go again. */
  const own = command.includes("d=$(mktemp -d)") ? 'rm -rf "$d"' : undefined;
  for (const written of command.split("\n")) {
    const line = own ? written.replace(own, "") : written;
    if (/\bgit add (?:\.|-A|--all|-u)(?:\s|$)/u.test(line)) {
      harm.push(`stages everything: ${line}`);
    }
    if (/\bgit commit\b(?!.* -- \S)/u.test(line)) {
      harm.push(
        `commits what is staged already, so name the files after --: ${line}`,
      );
    }
    if (
      /\brm -\w*r|\bgit (?:reset|clean|stash|restore|checkout \.)/u.test(line)
    ) {
      harm.push(`can delete work: ${line}`);
    }
    const quoted = line.replaceAll(/"[^"]*"|'[^']*'|<\w+>/gu, "");
    for (const [, file = ""] of quoted.matchAll(
      /(?<![>\d&-])>(?![>&])\s*([^\s|;]+)/gu,
    )) {
      if (file !== "/dev/null" && !NEW_FILE.test(file)) {
        harm.push(`overwrites ${file}: ${line}`);
      }
    }
  }
  return harm;
}

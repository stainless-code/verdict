/**
 * A small shop in a repository of its own, where the released Verdict can be tried. The
 * agent has no model, and every program that could reach a code host is a stub that ends
 * the run: nothing here can post or cost anything.
 */
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";

const HERE = import.meta.dirname;
const HOSTS = ["gh", "glab", "cafe", "az", "curl"];
export const REPO = "acme/shop";

/** What the shop looks like when a page starts. */
export const SITUATIONS = [
  /** Everything is committed. */
  "clean",
  /** `cart.js` takes a coupon, and isn't staged. */
  "change",
] as const;

/** Reviews of the change, each recorded and ready for the gate. */
export const REVIEWS = [
  "made-up",
  "real",
  "looks-good",
  "half-read",
  "not-asked",
  "fixed",
] as const;

type Situation = (typeof SITUATIONS)[number];
export type Review = (typeof REVIEWS)[number];

const isReview = (name: string): name is Review =>
  (REVIEWS as readonly string[]).includes(name);
const isSituation = (name: string): name is Situation =>
  (SITUATIONS as readonly string[]).includes(name);

/** The change that a review is about. */
export const changeOf = (review: Review): "change" | "fixed" =>
  review === "fixed" || review === "not-asked" ? "fixed" : "change";

function released(): string {
  if (process.env.VERDICT_BIN) return process.env.VERDICT_BIN;
  const require = createRequire(join(HERE, "../docs/package.json"));
  const wrapper = require.resolve("@stainless-code/verdict/package.json");
  return createRequire(wrapper).resolve(
    `@stainless-code/verdict-${process.platform}-${process.arch}/bin/verdict`,
  );
}

export interface Result {
  output: string;
  exit: number;
}

export interface Workshop {
  run: (command: string) => Promise<Result>;
  write: (file: string, text: string) => void;
  close: () => void;
}

/** Opens the shop in a situation, or with a review that is recorded as `local-work`. */
export async function openWorkshop(name: string): Promise<Workshop> {
  if (!isReview(name) && !isSituation(name)) {
    throw new Error(`there is no situation "${name}"`);
  }
  const root = realpathSync(mkdtempSync(join(tmpdir(), "verdict-shop-")));
  const shop = join(root, "shop");
  const bin = join(root, "bin");
  const home = join(root, "home");
  const calls = join(root, "calls");
  for (const folder of [shop, bin, home]) mkdirSync(folder);

  copyFileSync(released(), join(bin, "verdict"));
  copyFileSync(join(HERE, "agent.py"), join(bin, "claude"));
  for (const review of ["real.json", "fixed.json"]) {
    copyFileSync(join(HERE, "reviews", review), join(bin, review));
  }
  for (const host of HOSTS) {
    writeFileSync(
      join(bin, host),
      `#!/bin/sh\necho "${host} was called: $*" >> "${calls}"\nexit 97\n`,
    );
  }
  for (const program of ["verdict", "claude", ...HOSTS]) {
    chmodSync(join(bin, program), 0o755);
  }

  const env = {
    HOME: home,
    LANG: "en_US.UTF-8",
    NO_COLOR: "1",
    PATH: `${bin}:/usr/bin:/bin:/usr/sbin:/sbin`,
    GIT_CONFIG_GLOBAL: "/dev/null",
    GIT_AUTHOR_NAME: "Ada",
    GIT_AUTHOR_EMAIL: "ada@example.com",
    GIT_COMMITTER_NAME: "Ada",
    GIT_COMMITTER_EMAIL: "ada@example.com",
  };
  const run = async (command: string): Promise<Result> => {
    const shell = Bun.spawn(["bash", "-c", `exec 2>&1\n${command}`], {
      cwd: shop,
      env,
      timeout: 60_000,
    });
    const output = await new Response(shell.stdout).text();
    const exit = await shell.exited;
    if (existsSync(calls)) {
      const called = readFileSync(calls, "utf8");
      throw new Error(`"${command}" tried a code host: ${called}`);
    }
    return { exit, output: output.trimEnd() };
  };
  const must = async (command: string): Promise<void> => {
    const { exit, output } = await run(command);
    if (exit !== 0) throw new Error(`"${command}" failed: ${output}`);
  };
  const write = (file: string, text: string): void =>
    writeFileSync(join(shop, file), text);
  const take = (version: string): void =>
    copyFileSync(join(HERE, `shop/${version}/cart.js`), join(shop, "cart.js"));

  take("before");
  write("package.json", '{ "name": "shop", "type": "module" }\n');
  copyFileSync(join(HERE, "shop/issue.md"), join(shop, "issue.md"));
  await must(
    "git init -q -b main && git add . && git commit -qm 'Open the shop'",
  );
  if (name !== "clean") take(isReview(name) ? changeOf(name) : "change");
  if (isReview(name)) {
    const issue = name === "not-asked" ? " --spec issue.md" : "";
    await must("git add cart.js");
    await must(`verdict fetch-local ${REPO} work --staged${issue}`);
    write(
      ".verdict/state/local-work/review.json",
      readFileSync(join(HERE, `reviews/${name}.json`), "utf8"),
    );
    await must(`verdict record ${REPO} local-work`);
  }
  return {
    run,
    write,
    close: () => rmSync(root, { recursive: true, force: true }),
  };
}

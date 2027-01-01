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
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { homedir, tmpdir } from "node:os";
import { dirname, join } from "node:path";

import { verdict } from "./released";

const HERE = import.meta.dirname;
/** The names under which the stand-in is found. */
const AGENTS = ["claude", "codex", "opencode", "pi"];
/** Whoever calls one of these ends the run. */
const HOSTS = ["gh", "glab", "cafe", "az", "curl"];
const PULL_REQUEST = 12;
export const REPO = "acme/shop";

/** What the shop looks like when a page starts. */
export const SITUATIONS = [
  /** Everything is committed. */
  "clean",
  /** `cart.js` takes a coupon, and isn't staged. */
  "change",
  /** Mira has opened pull request 12, and `gh` is a program that knows only this one. */
  "pull-request",
  /** The same one, fetched, reviewed and recorded. */
  "reviewed",
  /** The review is on the pull request. */
  "posted",
  /** Mira has answered the comment. */
  "answered",
  /** Mira has pushed a second commit, which fixes it. */
  "pushed",
  /** The fix is reviewed, a test has proved it, and the comment is closed. */
  "proved",
] as const;

/** Changes that a page only looks at, so that no block has to make such files. */
export const CHANGES = [
  /** `cart.js`, a `.env` and a lockfile, all staged. */
  "with-secret",
  /** Only a lockfile, staged. */
  "only-lockfile",
  /** `cart.js` and a file of a megabyte, both staged. */
  "large",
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

/** The change, reviewed by the agent as `local-work` and recorded. So it has a cost. */
export const RUNS = [
  "reviewed-locally",
  /** The same one, in a repository with a limit for the month. */
  "reviewed-with-limit",
] as const;

/** Where Go keeps what it has built, so that a program on a page starts quickly. */
const GO = Object.fromEntries(
  Bun.which("go")
    ? ["GOCACHE", "GOMODCACHE", "GOVERSION"].map((name) => [
        name,
        Bun.spawnSync(["go", "env", name]).stdout.toString().trim(),
      ])
    : [],
);
if (GO.GOCACHE) GO.GOPROXY = "off";
const goVersion = GO.GOVERSION?.replace("go", "");
delete GO.GOVERSION;

type Situation = (typeof SITUATIONS)[number];
export type Review = (typeof REVIEWS)[number];

/**
 * On Linux, the sandbox has a temporary folder of its own, so Verdict refuses to review
 * code that lies in the one of the system.
 */
const PLACE =
  process.platform === "linux" ? join(homedir(), ".cache") : tmpdir();
if (process.platform === "linux") mkdirSync(PLACE, { recursive: true });

/**
 * Closed shops. Each is empty, and its folder stays until the end: on Linux, the sandbox of
 * another shop lists the folder around both, and doesn't start when an entry disappears.
 */
const closed: string[] = [];
process.once("exit", () => {
  for (const root of closed) rmSync(root, { recursive: true, force: true });
});

function close(root: string): void {
  for (const name of readdirSync(root))
    rmSync(join(root, name), { recursive: true, force: true });
  closed.push(root);
}

const HAS_PULL_REQUEST: readonly string[] = SITUATIONS.slice(2);

const isReview = (name: string): name is Review =>
  (REVIEWS as readonly string[]).includes(name);
const isChange = (name: string): name is (typeof CHANGES)[number] =>
  (CHANGES as readonly string[]).includes(name);
const isRun = (name: string): name is (typeof RUNS)[number] =>
  (RUNS as readonly string[]).includes(name);
const isSituation = (name: string): name is Situation =>
  (SITUATIONS as readonly string[]).includes(name);

/** The change that a review is about. */
export const changeOf = (review: Review): "change" | "fixed" =>
  review === "fixed" || review === "not-asked" ? "fixed" : "change";

export interface Result {
  output: string;
  exit: number;
}

export interface Workshop {
  run: (command: string) => Promise<Result>;
  write: (file: string, text: string) => void;
  close: () => void;
}

const prices = (): string =>
  Array.from(
    { length: 30_000 },
    (_, index) => `export const price${index + 1} = ${index + 1};\n`,
  ).join("");

/** Mira asks something below the first comment. */
function answer(file: string): void {
  const host = JSON.parse(readFileSync(file, "utf8"));
  const [thread] = host.threads;
  thread.comments.nodes.push({
    ...thread.comments.nodes[0],
    id: "PRRC_600",
    databaseId: 600,
    author: { __typename: "User", login: "mira" },
    body: "Isn’t a coupon always there? The form sends one.",
    createdAt: "2026-12-30T11:00:00Z",
    viewerDidAuthor: false,
  });
  thread.comments.totalCount = 2;
  writeFileSync(file, JSON.stringify(host));
}

/** What `/guides/prove-a-fix` does step by step. */
async function prove(
  must: (command: string) => Promise<void>,
  write: Workshop["write"],
): Promise<void> {
  const bundle = `.verdict/state/${PULL_REQUEST}`;
  const target = `${REPO} ${PULL_REQUEST}`;
  const proof = { verifyCmd: "node --test" };
  const sig = "6a0a0aed4d22ad47ed285bc6c7a0b3741b51f5a8";
  await must(`verdict fetch ${target}`);
  write(
    `${bundle}/review.json`,
    readFileSync(join(HERE, "reviews/done.json"), "utf8"),
  );
  write(`${bundle}/patch.json`, JSON.stringify({ findingSig: sig, ...proof }));
  await must(`verdict verify ${target} --sandbox`);
  write(
    `${bundle}/verification.json`,
    JSON.stringify([{ sig, verdict: "VERIFIED", ...proof }]),
  );
  await must(`verdict record ${target}`);
  await must(`verdict threads resolve ${target}`);
}

/** Opens the shop in a situation, or with a review that is recorded as `local-work`. */
export async function openWorkshop(name: string): Promise<Workshop> {
  if (
    !isReview(name) &&
    !isSituation(name) &&
    !isChange(name) &&
    !isRun(name)
  ) {
    throw new Error(`there is no situation "${name}"`);
  }
  const root = realpathSync(mkdtempSync(join(PLACE, "verdict-shop-")));
  const shop = join(root, "shop");
  const bin = join(root, "bin");
  const home = join(root, "home");
  const calls = join(root, "calls");
  for (const folder of [shop, bin, home]) mkdirSync(folder);

  copyFileSync(verdict(), join(bin, "verdict"));
  for (const agent of AGENTS) {
    copyFileSync(join(HERE, "agent.py"), join(bin, agent));
  }
  for (const review of ["real.json", "fixed.json", "done.json"]) {
    copyFileSync(join(HERE, "reviews", review), join(bin, review));
  }
  for (const host of HOSTS) {
    writeFileSync(
      join(bin, host),
      `#!/bin/sh\necho "${host} was called: $*" >> "${calls}"\nexit 97\n`,
    );
  }
  symlinkSync(Bun.which("node")!, join(bin, "node"));
  // For the programs on the pages below `/build`: the package as npm installs it, and the
  // Go module of this repository.
  symlinkSync(join(HERE, "../docs/node_modules"), join(root, "node_modules"));
  if (goVersion) {
    symlinkSync(Bun.which("go")!, join(bin, "go"));
    writeFileSync(
      join(root, "go.work"),
      `go ${goVersion}\nuse ./shop\nuse ${join(HERE, "../..")}\n`,
    );
  }
  for (const program of ["verdict", ...AGENTS, ...HOSTS]) {
    chmodSync(join(bin, program), 0o755);
  }

  const env = {
    ...GO,
    HOME: home,
    LANG: "en_US.UTF-8",
    // The same order of files on every system.
    LC_COLLATE: "C",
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
  const write = (file: string, text: string): void => {
    mkdirSync(dirname(join(shop, file)), { recursive: true });
    writeFileSync(join(shop, file), text);
  };
  const take = (version: string): void =>
    copyFileSync(join(HERE, `shop/${version}/cart.js`), join(shop, "cart.js"));

  take("before");
  copyFileSync(
    join(HERE, "shop/before/cart.test.js"),
    join(shop, "cart.test.js"),
  );
  write("package.json", '{ "name": "shop", "type": "module" }\n');
  copyFileSync(join(HERE, "shop/issue.md"), join(shop, "issue.md"));
  await must(
    "git init -q -b main && git add . && git commit -qm 'Open the shop'",
  );
  if (HAS_PULL_REQUEST.includes(name)) {
    copyFileSync(join(HERE, "github.py"), join(bin, "gh"));
    chmodSync(join(bin, "gh"), 0o755);
    writeFileSync(
      join(root, "github.json"),
      JSON.stringify({
        number: PULL_REQUEST,
        body: "A coupon takes its amount off the total. Tried in the shop with a coupon of 5.",
        draft: false,
        checks: [{ name: "lint", bucket: "pass" }],
        reviews: [],
        threads: [],
        comments: 500,
      }),
    );
    await must("git remote add origin https://github.com/acme/shop.git");
    await must("git switch -q -c coupon");
    take("change");
    await must("git commit -qam 'Take a coupon off the total'");
    await must("git switch -q main");
    const at = SITUATIONS.indexOf(name as Situation);
    const isPast = (other: Situation): boolean =>
      at >= SITUATIONS.indexOf(other);
    if (isPast("reviewed")) {
      await must(`verdict fetch ${REPO} ${PULL_REQUEST}`);
      write(
        `.verdict/state/${PULL_REQUEST}/review.json`,
        readFileSync(join(HERE, "reviews/real.json"), "utf8"),
      );
      await must(`verdict record ${REPO} ${PULL_REQUEST}`);
    }
    if (isPast("posted")) await must(`verdict post ${REPO} ${PULL_REQUEST}`);
    if (name === "answered") answer(join(root, "github.json"));
    if (isPast("pushed")) {
      await must("git switch -q coupon");
      take("done");
      await must("git commit -qam 'Stop at zero, with or without a coupon'");
      if (name === "proved") await prove(must, write);
      else await must("git switch -q main");
    }
  } else if (name !== "clean" && name !== "only-lockfile") {
    take(isReview(name) ? changeOf(name) : "change");
  }
  if (isChange(name)) {
    if (name === "with-secret") write(".env", "KEY=1\n");
    if (name === "large") write("prices.js", prices());
    else write("package-lock.json", "{}\n");
    await must("git add .");
  }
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
  if (isRun(name)) {
    if (name === "reviewed-with-limit") {
      const defaults = { monthly_budget_usd: 50 };
      write(
        ".verdict/config.json",
        JSON.stringify({ schema_version: "1", defaults }),
      );
      await must("git add .verdict/config.json");
      await must("git commit -qm 'A limit' -- .verdict/config.json");
    }
    await must("git add cart.js");
    await must(`verdict fetch-local ${REPO} work --staged`);
    await must(`verdict run ${REPO} local-work --agent claude`);
    await must(`verdict record ${REPO} local-work`);
  }
  return {
    run,
    write,
    close: () => close(root),
  };
}

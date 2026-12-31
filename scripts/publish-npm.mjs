#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { gunzipSync } from "node:zlib";
import {
  REPO_ROOT,
  generateNpmTree,
  loadContract,
  shortName,
} from "./generate-npm.mjs";

// npm has taken 9.5 minutes to serve an accepted package (0.10.0, linux-x64).
// The release job's timeout-minutes covers both waits: this one for the
// platform packages, and half of it for the wrapper.
const WAIT_SECONDS = 30 * 60;
const POLL_SECONDS = 20;
const FETCH_SECONDS = 2 * 60;
const VIEW_SECONDS = 2 * 60;
const LOCAL_PACK_MS = 2 * 60 * 1000;

function seconds(arg, flag) {
  const value = Number(arg.slice(flag.length));
  if (arg === flag || !Number.isFinite(value) || value < 0) {
    throw new Error(`${flag} wants a number of seconds, got: ${arg}`);
  }
  return value;
}

function parseArgs(argv) {
  const out = {};
  for (const arg of argv) {
    if (arg === "--dry-run") {
      out.dryRun = true;
    } else if (arg === "--require-client") {
      out.requireClient = true;
    } else if (arg === "--skip-existing") {
      out.skipExisting = true;
    } else if (arg.startsWith("--dist=")) {
      out.dist = arg.slice("--dist=".length);
    } else if (arg.startsWith("--client-dist=")) {
      out.clientDist = arg.slice("--client-dist=".length);
    } else if (arg.startsWith("--out=")) {
      out.out = arg.slice("--out=".length);
    } else if (arg.startsWith("--version=")) {
      out.version = arg.slice("--version=".length);
    } else if (arg.startsWith("--bins=")) {
      out.bins = arg.slice("--bins=".length);
    } else if (arg.startsWith("--wait-seconds=")) {
      out.waitSeconds = seconds(arg, "--wait-seconds=");
    } else if (arg.startsWith("--poll-seconds=")) {
      out.pollSeconds = seconds(arg, "--poll-seconds=");
    } else if (arg.startsWith("--fetch-seconds=")) {
      out.fetchSeconds = seconds(arg, "--fetch-seconds=");
    } else if (arg.startsWith("--view-seconds=")) {
      out.viewSeconds = seconds(arg, "--view-seconds=");
    } else {
      throw new Error(`unexpected argument: ${arg}`);
    }
  }
  return out;
}

function npmBin() {
  return process.env.NPM_BIN ?? "npm";
}

function npmPublish(pkgDir, extraArgs) {
  const child = spawnSync(npmBin(), ["publish", pkgDir, ...extraArgs], {
    stdio: "inherit",
  });
  if (child.status !== 0) {
    throw new Error(
      `npm publish failed for ${pkgDir}. If npm says this version exists, an ` +
        `earlier run uploaded it and npm does not list it yet: re-run later. ` +
        `If npm never lists it, release a new patch version`,
    );
  }
}

function npmPublished(name, version, timeoutMs) {
  const child = spawnSync(npmBin(), ["view", `${name}@${version}`, "version"], {
    encoding: "utf8",
    timeout: Math.max(1, Math.ceil(timeoutMs)),
    killSignal: "SIGKILL",
  });
  if (child.error?.code === "ETIMEDOUT") {
    throw new Error(
      `npm did not say within ${clock(timeoutMs)} whether it has ` +
        `${name}@${version}. Re-run all jobs once the registry answers`,
    );
  }
  return child.status === 0 && child.stdout.trim() === version;
}

const NO_ANSWER = "no answer in time";

function npmPack(spec, dest, timeoutMs) {
  mkdirSync(dest, { recursive: true });
  const child = spawnSync(
    npmBin(),
    [
      "pack",
      spec,
      "--json",
      "--ignore-scripts",
      // npm 11.11.0 takes the tarball from its cache, where publishing put it,
      // while the registry still answers 404.
      "--prefer-online",
      `--pack-destination=${dest}`,
    ],
    {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
      // spawnSync reads 0 as no limit, and waits on for a child that ignores
      // SIGTERM.
      timeout: Math.max(1, Math.ceil(timeoutMs)),
      killSignal: "SIGKILL",
    },
  );
  let report;
  try {
    report = JSON.parse(child.stdout);
  } catch {
    report = {};
  }
  if (child.error?.code === "ETIMEDOUT") {
    return { code: NO_ANSWER, summary: "" };
  }
  if (child.status !== 0) {
    const code = report.error?.code ?? child.error?.code ?? "no error code";
    return { code, summary: report.error?.summary ?? "" };
  }
  // npm 11 prints an array, npm 12 an object keyed by package name.
  const [packed] = Object.values(report);
  if (typeof packed?.filename !== "string") {
    return { code: "npm pack named no file", summary: "" };
  }
  return { tar: gunzipSync(readFileSync(join(dest, packed.filename))) };
}

// missingReason fetches a published package the way an installer does: npm
// reads the metadata, downloads the tarball and checks its integrity. It
// returns why the package cannot be installed yet, or "" once it can, and
// throws on a wrong file, which no wait repairs. The tar is compared with the
// one packed from target.dir, not with an integrity noted at upload: a second
// run uploads nothing and must still refuse the wrong file. Unpacked, because
// the compressed bytes depend on the zlib of the machine.
function missingReason(target, version, scratch, timeoutMs) {
  const spec = `${target.name}@${version}`;
  const got = npmPack(spec, join(scratch, "registry"), timeoutMs);
  if (got.code === "EINTEGRITY") {
    throw new Error(
      `npm serves a tarball for ${spec} that does not match its integrity: ${got.summary}`,
    );
  }
  if (got.code === "E404" && got.summary.includes(".tgz")) {
    return "listed, tarball 404";
  }
  if (got.code === "E404" || got.code === "ETARGET") {
    return "not listed";
  }
  if (got.code !== undefined) {
    return got.code;
  }
  const local = npmPack(target.dir, join(scratch, "local"), LOCAL_PACK_MS);
  if (local.code !== undefined) {
    throw new Error(`npm pack failed for ${target.dir}: ${local.code}`);
  }
  if (!got.tar.equals(local.tar)) {
    throw new Error(
      `npm serves other content for ${spec} than ${target.dir} holds`,
    );
  }
  return "";
}

function sleep(ms) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

function clock(ms) {
  const total = Math.floor(ms / 1000);
  return `${Math.floor(total / 60)}m${String(total % 60).padStart(2, "0")}s`;
}

// waitUntilServed returns once npm serves every target, and throws with the
// names of those it does not serve after limitMs. The first round asks for
// every target, whatever the limit. Later no fetch starts after the limit or
// runs past it, so a registry that never answers cannot use up the job's
// timeout, which would end the run without a name.
function waitUntilServed(targets, version, { limitMs, pollMs, fetchMs }) {
  const scratch = mkdtempSync(join(tmpdir(), "verdict-npm-"));
  const start = Date.now();
  const left = () => start + limitMs - Date.now();
  // check returns why the target is still missing, or "". A fetch the limit
  // cut short says nothing new: the reason of the round before stands.
  const check = (target) => {
    if (target.reason === undefined) {
      return missingReason(target, version, scratch, fetchMs);
    }
    const timeoutMs = Math.min(fetchMs, left());
    if (timeoutMs <= 0) {
      return target.reason;
    }
    const reason = missingReason(target, version, scratch, timeoutMs);
    return reason === NO_ANSWER && timeoutMs < fetchMs ? target.reason : reason;
  };
  let missing = targets;
  try {
    for (;;) {
      missing = missing.flatMap((target) => {
        const reason = check(target);
        if (reason !== "") {
          return [{ ...target, reason }];
        }
        process.stdout.write(`npm: ${target.name}@${version} is served\n`);
        return [];
      });
      if (missing.length === 0) {
        return;
      }
      const names = missing
        .map((target) => `${target.name}@${version} (${target.reason})`)
        .join(", ");
      if (left() <= 0) {
        throw new Error(`npm does not serve ${names} after ${clock(limitMs)}`);
      }
      process.stdout.write(
        `npm: waiting for ${names}, ${clock(limitMs - left())} of ${clock(limitMs)}\n`,
      );
      sleep(Math.max(0, Math.min(pollMs, left())));
    }
  } finally {
    rmSync(scratch, { recursive: true, force: true });
  }
}

function main(argv) {
  const args = parseArgs(argv);
  const dryRun = args.dryRun === true || process.env.PUBLISH_DRY_RUN === "1";
  const requireClient =
    args.requireClient === true || process.env.PUBLISH_REQUIRE_CLIENT === "1";
  const dist = args.dist ?? join(REPO_ROOT, "dist");
  const out = args.out ?? join(dist, "npm");
  const contract = loadContract();
  const tree = generateNpmTree({
    dist,
    out,
    bins: args.bins,
    version: args.version,
    clientDist: args.clientDist,
    requireClient,
  });
  // --bins stages explicit binaries; there is no dist archive version to
  // compare against (dry runs and the contract test use this path).
  if (
    !dryRun &&
    args.bins === undefined &&
    tree.archiveVersion !== tree.version
  ) {
    throw new Error(
      `dist archives are v${tree.archiveVersion}, refusing to publish v${tree.version}`,
    );
  }
  const extra = [...contract.npm.publishArgs];
  if (dryRun) {
    extra.push("--dry-run");
  }
  const skipExisting = args.skipExisting === true && !dryRun;
  const platforms = contract.archives.map((entry) => ({
    name: entry.npmPackage,
    dir: join(out, shortName(entry.npmPackage)),
  }));
  const wrapper = { name: contract.npm.wrapper, dir: tree.wrapperDir };
  let published = 0;
  let skipped = 0;
  const viewMs = (args.viewSeconds ?? VIEW_SECONDS) * 1000;
  const wait = {
    limitMs: (args.waitSeconds ?? WAIT_SECONDS) * 1000,
    pollMs: (args.pollSeconds ?? POLL_SECONDS) * 1000,
    fetchMs: (args.fetchSeconds ?? FETCH_SECONDS) * 1000,
  };
  const publish = (target) => {
    if (skipExisting && npmPublished(target.name, tree.version, viewMs)) {
      process.stdout.write(
        `npm: ${target.name}@${tree.version} already published; skipping\n`,
      );
      skipped += 1;
      return;
    }
    npmPublish(target.dir, extra);
    published += 1;
  };
  platforms.forEach(publish);
  const advice =
    `If npm was only slow, re-run all jobs: npm takes a version once, so the ` +
    `next run uploads nothing again and waits for the same files. If a file is ` +
    `wrong or never arrives, v${tree.version} cannot be repaired: release a new ` +
    `patch version`;
  if (!dryRun) {
    // npm leaves out an optional dependency it cannot fetch and reports
    // success, so the wrapper must not become `latest` before all six are
    // there.
    try {
      waitUntilServed(platforms, tree.version, wait);
    } catch (error) {
      throw new Error(
        `${error.message}. This run does not publish ${wrapper.name}. ${advice}`,
      );
    }
  }
  publish(wrapper);
  if (!dryRun) {
    try {
      waitUntilServed([wrapper], tree.version, {
        ...wait,
        limitMs: wait.limitMs / 2,
      });
    } catch (error) {
      throw new Error(`${error.message}. ${advice}`);
    }
  }
  process.stdout.write(
    `npm: published ${published} package(s), skipped ${skipped} v${tree.version}${dryRun ? " (dry run)" : ""}\n`,
  );
}

try {
  if (process.argv[1] === fileURLToPath(import.meta.url)) {
    main(process.argv.slice(2));
  }
} catch (error) {
  process.stderr.write(`publish-npm: ${error.message}\n`);
  process.exit(1);
}

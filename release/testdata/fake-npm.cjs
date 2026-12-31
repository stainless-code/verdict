#!/usr/bin/env node
// A registry that forgets nothing and serves late. FAKE_NPM_DIR holds what was
// published and calls.log. FAKE_NPM_PLAN maps a package name to its answers to
// one fetch after the other; the last one repeats, and "ok" is the default. The
// key "view <name>" with "hang" is a listing that never answers.
const fs = require("node:fs");
const path = require("node:path");
const zlib = require("node:zlib");

const state = process.env.FAKE_NPM_DIR;
const plan = JSON.parse(process.env.FAKE_NPM_PLAN);
const [command, target, ...flags] = process.argv.slice(2);
const file = (name, kind) =>
  path.join(state, `${name.replace("/", "+")}.${kind}`);
const log = (line) =>
  fs.appendFileSync(path.join(state, "calls.log"), `${line}\n`);
const fail = (code, summary) => {
  console.log(JSON.stringify({ error: { code, summary, detail: "" } }));
  process.exit(1);
};
const local = (dir) => {
  const { name, version } = JSON.parse(
    fs.readFileSync(path.join(dir, "package.json"), "utf8"),
  );
  return { name, version, tar: `tar of ${name}@${version}` };
};
// The level differs between the two sides, as the zlib of two machines does.
const packed = (name, tar, level) => {
  const dest = flags
    .find((flag) => flag.startsWith("--pack-destination="))
    .slice("--pack-destination=".length);
  const filename = `${name.slice(1).replace("/", "-")}.tgz`;
  fs.writeFileSync(path.join(dest, filename), zlib.gzipSync(tar, { level }));
  const entry = { name, filename };
  console.log(
    JSON.stringify(
      process.env.FAKE_NPM_MAJOR === "11" ? [entry] : { [name]: entry },
    ),
  );
};

if (command === "publish") {
  const { name, tar } = local(target);
  log(`publish ${name}`);
  if (fs.existsSync(file(name, "tar"))) {
    console.error("You cannot publish over the previously published versions");
    process.exit(1);
  }
  fs.writeFileSync(file(name, "tar"), tar);
} else if (command === "view") {
  const at = target.lastIndexOf("@");
  if (plan[`view ${target.slice(0, at)}`]?.[0] === "hang") {
    process.on("SIGTERM", () => {});
    setInterval(() => {}, 1000);
    return;
  }
  if (!fs.existsSync(file(target.slice(0, at), "tar"))) {
    process.exit(1);
  }
  console.log(target.slice(at + 1));
} else if (command === "pack" && path.isAbsolute(target)) {
  const { name, tar } = local(target);
  packed(name, tar, 9);
} else if (command === "pack") {
  const name = target.slice(0, target.lastIndexOf("@"));
  const count = file(name, "fetches");
  const seen = fs.existsSync(count) ? fs.readFileSync(count).length : 0;
  fs.appendFileSync(count, ".");
  const answers = plan[name] ?? ["ok"];
  let answer = answers[Math.min(seen, answers.length - 1)];
  if (!fs.existsSync(file(name, "tar"))) {
    answer = "unlisted";
  } else if (answer === "no-tarball" && !flags.includes("--prefer-online")) {
    answer = "ok"; // npm 11.11.0: from the cache that publishing filled
  }
  log(`fetch ${name} ${answer}`);
  if (answer === "unlisted") {
    fail("ETARGET", `No matching version found for ${target}.`);
  } else if (answer === "no-tarball") {
    fail("E404", `Not Found - GET https://registry.example/${name}/-/x.tgz`);
  } else if (answer === "hang") {
    process.on("SIGTERM", () => {});
    setInterval(() => {}, 1000);
  } else if (answer === "bad-integrity") {
    fail("EINTEGRITY", "sha512-a integrity checksum failed, got sha512-b");
  } else if (answer === "other-content") {
    packed(name, "tar of something else", 1);
  } else {
    packed(name, fs.readFileSync(file(name, "tar")), 1);
  }
} else {
  process.exit(64);
}

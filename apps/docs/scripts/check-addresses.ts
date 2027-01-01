/**
 * Checks the addresses of the built site: each one in the sitemap has a page that names
 * itself as canonical, and each link of each page and of the repository
 * (`product.linkedFrom`) leads to a file, or to a page and a heading.
 *
 * With `--release`, a wrong link in the repository is a problem and not a note: the
 * READMEs change in the release that puts the site online.
 */
import { spawnSync } from "node:child_process";
import { globSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";

import { product } from "../product";

const { base: BASE, site: SITE } = product;
const HREF = new RegExp(`\\s(?:href|src)="${BASE}(/[^"]*)?"`, "gu");
const release = process.argv.includes("--release");
const dist = join(import.meta.dirname, "../dist");
const texts = new Map<string, string>();
const read = (file: string): string => {
  const text = texts.get(file) ?? readFileSync(join(dist, file), "utf8");
  texts.set(file, text);
  return text;
};
const isFile = (file: string): boolean =>
  statSync(join(dist, file), { throwIfNoEntry: false })?.isFile() ?? false;

const problems: string[] = [];
const notes: string[] = [];

const isPage = (route: string): boolean => isFile(join(route, "index.html"));

/** What is wrong with a link, or nothing. */
function linkProblem(link: string): string | undefined {
  const [written = "", heading] = link.split("#");
  const route = written.replace(/(?<=.)\/$/u, "") || "/";
  if (/\.[a-z][a-z0-9]*$/u.test(route)) {
    return isFile(route) ? undefined : "isn't there";
  }
  if (!isPage(route)) return "isn't a page";
  if (heading && !read(join(route, "index.html")).includes(`id="${heading}"`)) {
    return `has no heading #${heading}`;
  }
  return undefined;
}

const addresses = [
  ...read("sitemap.xml").matchAll(/<loc>([^<]+)<\/loc>/gu),
].map(([, address = ""]) => address);
for (const address of addresses) {
  const route = address.slice(SITE.length + BASE.length) || "/";
  if (!isPage(route)) {
    problems.push(`${address} is in the sitemap and has no page`);
    continue;
  }
  const canonical = /<link[^>]*rel="canonical"[^>]*>/u.exec(
    read(join(route, "index.html")),
  )?.[0];
  if (!canonical?.includes(`href="${address}"`)) {
    problems.push(`${address} has another canonical link: ${canonical}`);
  }
}

const pages = globSync("**/*.html", { cwd: dist });
for (const page of pages) {
  const links = [...read(page).matchAll(HREF)].map(([, link = "/"]) => link);
  for (const link of new Set(links)) {
    const problem = linkProblem(link);
    if (problem) problems.push(`${page}: ${link} ${problem}`);
  }
}

const repository = join(import.meta.dirname, "../../..");
const { stdout } = spawnSync(
  "git",
  [
    "grep",
    "-hoE",
    `${SITE}${BASE}/[a-z][A-Za-z0-9/._#-]*`,
    "--",
    ...product.linkedFrom,
  ],
  { cwd: repository, encoding: "utf8" },
);
const inRepository = new Set(stdout.trim().split("\n").filter(Boolean));
for (const link of inRepository) {
  const route = link.replace(/[.]$/u, "").slice(SITE.length + BASE.length);
  const problem = linkProblem(route);
  if (problem) notes.push(`the repository links to ${route}, which ${problem}`);
}

if (release) problems.push(...notes);
else if (notes.length > 0) {
  console.log(
    `check-addresses: still to do, ${notes.length} links in the repository`,
  );
}
if (problems.length > 0) {
  console.error(problems.map((line) => `check-addresses: ${line}`).join("\n"));
  process.exit(1);
}
console.log(
  `check-addresses: the links of ${pages.length} pages, ${addresses.length} in the sitemap, ${inRepository.size} links in the repository`,
);

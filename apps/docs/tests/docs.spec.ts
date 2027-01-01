import { readFileSync } from "node:fs";
import { join } from "node:path";

import { expect, test } from "@playwright/test";

import { product } from "../product";

const dist = join(import.meta.dirname, "../dist");
const at = (route: string): string => product.base + route;

test("the marks of the runner stay out of what an agent reads", async ({
  request,
}) => {
  for (const file of ["/start/quickstart.md", "/rules.md", "/llms-full.txt"]) {
    const answer = await request.get(at(file));
    expect(answer.ok(), file).toBe(true);
    const text = await answer.text();
    expect(text).toContain("verdict gate");
    expect(text).not.toMatch(/\{\/\* (?:shop|not run)/u);
  }
});

test("a line of the table leads to its check", async ({ page }) => {
  await page.goto(at("/rules"));
  const links = page.locator("article table a, main table a");
  for (const link of await links.all()) {
    const id = (await link.getAttribute("href"))!.split("#")[1]!;
    await expect(page.locator(`[id="${id}"]`)).toHaveCount(1);
  }
  await expect(links).toHaveCount(8);
});

const routes = [
  ...readFileSync(join(dist, "sitemap.xml"), "utf8").matchAll(
    /<loc>([^<]+)<\/loc>/gu,
  ),
].map(([, address = ""]) => address.slice(product.site.length));

test("no page is wider than a small phone, or complains", async ({ page }) => {
  test.setTimeout(90_000);
  await page.setViewportSize({ width: 320, height: 700 });
  const problems: string[] = [];
  page.on("pageerror", (error) =>
    problems.push(`${page.url()}: ${error.message}`),
  );
  for (const route of routes) {
    await page.goto(route, { waitUntil: "load" });
    const width = await page.evaluate(
      () => document.documentElement.scrollWidth,
    );
    if (width > 320) problems.push(`${route} is ${width} wide`);
  }
  expect(problems).toEqual([]);
});

import { expect, test } from "@playwright/test";

import { story } from "../pages/_signature";
import { product } from "../product";

const address = `${product.base}${story.href}`;

test("the maker's plate and the menu of the logo lead to the story", async ({
  page,
}) => {
  await page.goto(`${product.base}/`);
  await page.getByRole("link", { name: "Verdict", exact: true }).first().click({
    button: "right",
  });
  await expect(
    page.getByRole("menuitem", { name: story.label }),
  ).toHaveAttribute("href", address);
  await page.keyboard.press("Escape");
  await page.getByRole("link", { name: story.label }).click();
  await expect(page).toHaveURL(new RegExp(`${address}$`, "u"));
  await expect(page.getByRole("heading", { level: 1 })).toContainText(
    "The story",
  );
});

test("each chapter can be reached, and is marked", async ({ page }) => {
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto(address);
  const marks = page.getByRole("navigation", { name: "Chapters" });
  for (const chapter of ["A small sum", "Your turn"]) {
    const mark = marks.getByRole("link", { name: chapter });
    await mark.click();
    await expect(mark).toHaveAttribute("aria-current", "step");
  }
});

test("the story can be read without a script", async ({ browser }) => {
  const context = await browser.newContext({ javaScriptEnabled: false });
  const page = await context.newPage();
  await page.goto(address);
  await expect(page.locator(".picture")).toBeVisible();
  await expect(
    page.getByRole("link", { name: /report on Walton junction/u }),
  ).toHaveAttribute("href", /railwaysarchive\.co\.uk/u);
  await context.close();
});

test("only these two pages load the 3D code", async ({ page }) => {
  const loaded: string[] = [];
  page.on("request", (request) => {
    if (/\/scene\.[^/]+\.js$/u.test(request.url())) loaded.push(page.url());
  });
  for (const route of ["/start/quickstart", "/roadmap", "/"]) {
    await page.goto(product.base + route);
    await page.waitForLoadState("networkidle");
  }
  expect(loaded).toEqual([expect.stringMatching(/\/verdict\/?$/u)]);
});

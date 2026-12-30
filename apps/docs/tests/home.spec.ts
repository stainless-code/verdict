import { expect, test } from "@playwright/test";

import { product } from "../product";

const SCENES = [
  ["A made-up line", "No.", "There is no such line", "Evidence"],
  ["A real bug", "No.", "An important finding is open", "Findings"],
  ["“Looks good”", "No.", "Nothing shows that it was read", "Evidence"],
  ["Half of it read", "No.", "Three of seven lines", "Coverage"],
  ["Not as asked", "No.", "The issue asks for more", "Issue"],
  ["Fixed", "Yes.", "Everything was read", undefined],
] as const;

for (const [name, viewport] of [
  ["desktop", { width: 1440, height: 900 }],
  ["phone", { width: 390, height: 844 }],
] as const) {
  test.describe(name, () => {
    test.use({ viewport });

    test("each review gets its answer and its reason", async ({ page }) => {
      await page.goto(`${product.base}/`);
      const stage = page.getByRole("region", { name: "Try it on this page" });
      const got = stage.locator("[data-got]");
      await expect(got).toBeInViewport({ ratio: 0.9 });
      for (const [scene, answer, reason, failed] of SCENES) {
        await stage.getByRole("button", { name: scene }).click();
        await expect(got).toContainText(answer);
        await expect(got).toContainText(reason);
        await expect(stage.getByRole("status")).toContainText(reason);
        const wrong = stage.locator('[data-check][data-status="fail"]');
        await expect(wrong).toHaveText(failed ? [failed] : []);
      }
      await expect(stage.locator("[data-view]:visible")).toHaveCount(1);
    });
  });
}

test("another rule gives another answer, from the keyboard", async ({
  page,
}) => {
  await page.goto(`${product.base}/`);
  const got = page.locator("[data-got]");
  await page.getByRole("button", { name: "A real bug" }).press("Enter");
  await expect(got).toContainText("No.");
  const rule = page.getByRole("button", { name: /^Stops a merge/u });
  await rule.press("Enter");
  await rule.press("Enter");
  await expect(rule).toContainText("Only critical");
  await expect(got).toContainText("Yes.");
});

test("says no and why without a script", async ({ browser }) => {
  const context = await browser.newContext({ javaScriptEnabled: false });
  const page = await context.newPage();
  await page.goto(`${product.base}/`);
  await expect(page.locator("[data-got]")).toContainText("There is no such");
  await expect(page.locator("[data-view]:visible")).toHaveCount(1);
  await context.close();
});

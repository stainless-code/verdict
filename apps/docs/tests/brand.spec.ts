import { expect, test } from "@playwright/test";

test("the logo in 3D loads when somebody comes near it", async ({ page }) => {
  const scripts: string[] = [];
  page.on("request", (request) => {
    if (/\/steel\.[^/]+\.js$/u.test(request.url())) scripts.push(request.url());
  });
  await page.goto("/verdict/brand");
  await expect(page.getByAltText("The Verdict logo in steel")).toBeVisible();
  await page.waitForLoadState("networkidle");
  expect(scripts).toHaveLength(0);

  await page.getByRole("button", { name: "Milled" }).hover();
  await expect.poll(() => scripts.length).toBe(1);
  await page.getByRole("button", { name: "Milled" }).click();
  await expect(page.getByRole("button", { name: "Milled" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
});

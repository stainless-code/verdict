import { expect, test } from "@playwright/test";

import { changelog, roadmap } from "../pages/_signature";
import { product } from "../product";

const at = (route: string): string => product.base + route;

test("the changelog shows what is new since your version", async ({ page }) => {
  await page.goto(at("/changelog"));
  await expect(page.getByText(changelog.lead)).toBeVisible();
  const have = page.getByLabel("You have");
  const newer = page.locator("li[data-new]");
  const update = page.getByRole("button", { name: /^npm i -g/u });
  const hole = page.getByRole("heading", { name: /has a security hole/u });
  await expect(newer).toHaveCount(0);
  await expect(update).toBeHidden();

  await have.selectOption("0.13.1");
  await expect(page.getByRole("status")).toContainText("releases since then");
  await expect(page.locator("[data-release='0.13.2']")).toHaveAttribute(
    "data-new",
  );
  await expect(page.locator("[data-release='0.13.1']")).not.toHaveAttribute(
    "data-new",
  );
  await expect(
    page.getByText("You have this one").filter({ visible: true }),
  ).toHaveCount(1);
  await expect(hole).toBeVisible();
  await expect(update).toBeVisible();

  // Each step leads to the part of the page that says it.
  await have.selectOption("0.12.0");
  const step = page.locator("[data-step='0.13.0'] a");
  await expect(step).toBeVisible();
  await step.click();
  await expect(page.locator("#look-at-this-before-you-update")).toBeVisible();

  // The choice is kept. Too old for the hole, and right after it: no notice.
  await page.goto(at("/changelog"));
  await expect(have).toHaveValue("0.12.0");
  for (const version of ["0.7.0", "0.13.2"]) {
    await have.selectOption(version);
    await expect(hole).toBeHidden();
  }
  for (const version of ["0.8.0", "0.9.1"]) {
    await have.selectOption(version);
    await expect(hole).toBeVisible();
  }
});

test("a part of the roadmap shows its text, also from the keyboard", async ({
  page,
}) => {
  await page.goto(at("/roadmap"));
  await expect(page.getByText(roadmap.lead)).toBeVisible();
  const windows = page.getByRole("button", { name: /^Windows, ideas/u });
  const question = page.getByRole("heading", {
    name: "Can Windows have a sandbox too?",
  });
  await expect(question).toBeHidden();
  await windows.click();
  await expect(question).toBeVisible();
  await expect(windows).toHaveAttribute("aria-pressed", "true");
  const proof = page.getByRole("button", { name: /^Proof, works today/u });
  await proof.focus();
  await page.keyboard.press("Space");
  await expect(question).toBeHidden();
  await expect(
    page.getByRole("heading", { name: "Is it really fixed?" }),
  ).toBeVisible();
  await page.reload();
  await expect(proof).toHaveAttribute("aria-pressed", "true");
});

test("both lists can be read without a script", async ({ browser }) => {
  const context = await browser.newContext({ javaScriptEnabled: false });
  const page = await context.newPage();
  await page.goto(at("/changelog"));
  await expect(page.getByLabel("You have")).toBeHidden();
  await expect(page.getByRole("heading", { name: /^0\.1\.0/u })).toBeVisible();
  await page.goto(at("/roadmap"));
  await page.getByRole("link", { name: /^Windows, ideas/u }).click();
  await expect(page).toHaveURL(/#windows$/u);
  for (const question of [/sandbox too/u, /really fixed/u])
    await expect(page.getByRole("heading", { name: question })).toBeVisible();
  await context.close();
});

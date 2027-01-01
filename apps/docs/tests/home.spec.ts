import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";

import { BOXES, project } from "../pages/_signature/frame/layout";
import { product } from "../product";
import {
  anyGraphics,
  atRest,
  contextsOf,
  drawsOf,
  noGraphics,
  OUTLINE,
  watchGraphics,
} from "./object";

const SCENES = [
  ["A made-up line", "No.", "There is no such line", ["evidence", "findings"]],
  ["A real bug", "No.", "An important finding is open", ["findings"]],
  ["“Looks good”", "No.", "Nothing shows that it was read", ["evidence"]],
  ["Half of it read", "No.", "Three of seven lines", ["coverage"]],
  ["Not as asked", "No.", "The issue asks for more", ["spec"]],
  ["Fixed", "Yes.", "Everything was read", []],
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
        const back = stage.locator('[data-check][data-over="false"]');
        await expect
          .poll(() =>
            back.evaluateAll((all) =>
              all.map((one) => (one as HTMLElement).dataset.check),
            ),
          )
          .toEqual([...failed]);
      }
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
  await expect(page.locator("[data-still]")).toBeVisible();
  await expect(page.getByRole("button", { name: "Try to merge" })).toBeHidden();
  await context.close();
});

test("without graphics, the picture stays for the first review, and words come for another", async ({
  page,
}) => {
  await page.addInitScript(noGraphics);
  await page.goto(`${product.base}/`);
  await page.waitForLoadState("networkidle");
  const facts = page.locator(".facts");
  await expect(page.locator("[data-still]")).toBeVisible();
  await page.getByRole("button", { name: "Half of it read" }).click();
  await expect(page.locator("[data-still]")).toBeHidden();
  await expect(facts).toContainText("4 of 7");
  await expect(facts).toBeInViewport({ ratio: 0.9 });
  await page.getByRole("button", { name: "A made-up line" }).click();
  await expect(page.locator("[data-still]")).toBeVisible();
});

test("a merge is refused with the reason, then the bug is fixed, and it goes through", async ({
  page,
}) => {
  await page.addInitScript(noGraphics);
  await page.goto(`${product.base}/`);
  const status = page.getByRole("status").first();
  const pull = page.locator("[data-pull]");
  await pull.click();
  await expect(status).toContainText(
    "The lever doesn’t move. There is no such line",
  );
  await page.getByRole("button", { name: "Send it back" }).click();
  await expect(status).toContainText("An important finding is open");
  await page.getByRole("button", { name: "Fix the bug" }).press("Enter");
  await expect(status).toContainText("Yes.");
  await expect(pull).toBeFocused();
  await expect(pull).toHaveText("Merge");
  await pull.press("Enter");
  await expect(status).toContainText("the pull was yours");
});

test("nothing covers the object, at any width", async ({ page }) => {
  test.setTimeout(60_000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(noGraphics);
  await page.goto(`${product.base}/`);
  await page.evaluate(() => document.fonts.ready);
  const problems: string[] = [];
  for (const [width, height] of [
    [320, 568],
    [360, 740],
    [390, 844],
    [430, 932],
    [600, 900],
    [768, 1024],
    [1024, 768],
    [1088, 800],
    [1089, 800],
    [1100, 700],
    [1180, 820],
    [1280, 720],
    [1366, 768],
    [1440, 900],
    [1680, 1050],
    [1920, 1080],
    [2560, 1100],
    [2560, 1440],
  ] as const) {
    await page.setViewportSize({ width, height });
    const at = `${width}x${height}`;
    const { aspect, view } = BOXES[width > 1088 ? "wide" : "narrow"];
    const places = OUTLINE.map((point) => project(view, aspect, point));
    const found = await page.evaluate((outline) => {
      const box = document.querySelector("[data-box]")!.getBoundingClientRect();
      const others = [
        ...document.querySelectorAll(
          ".desk > *, .words > *, .start > *, .maker, header a, header button",
        ),
      ]
        .flatMap((other) => {
          // A heading is as wide as its letters, not as its place.
          const areas = [other, ...other.querySelectorAll("*")]
            .flatMap(({ childNodes }) => [...childNodes])
            .filter(({ nodeType }) => nodeType === Node.TEXT_NODE)
            .flatMap((text) => {
              const letters = document.createRange();
              letters.selectNode(text);
              return [...letters.getClientRects()];
            });
          if (!other.matches("h1")) areas.push(other.getBoundingClientRect());
          const name = other.className || other.tagName;
          return areas.map((area) => ({ area, name }));
        })
        .filter(({ area }) => area.width > 2);
      const points = outline.map(({ x, y }) => ({
        x: box.left + x * box.width,
        y: box.top + y * box.height,
      }));
      return {
        width: box.width,
        covered: others
          .filter(({ area }) =>
            points.some(
              ({ x, y }) =>
                x > area.left &&
                x < area.right &&
                y > area.top &&
                y < area.bottom,
            ),
          )
          .map(({ name }) => String(name)),
        outside: points.some(({ x }) => x < 0 || x > innerWidth),
        scrolls: document.documentElement.scrollWidth > innerWidth,
      };
    }, places);
    if (found.covered.length > 0) problems.push(`${at}: ${found.covered}`);
    if (found.outside) problems.push(`${at}: outside of the window`);
    if (found.scrolls) problems.push(`${at}: wider than the window`);
    if (found.width < Math.min(width, 480) * 0.9)
      problems.push(`${at}: only ${found.width} wide`);
  }
  expect(problems).toEqual([]);
});

for (const [width, height] of [
  [320, 568],
  [390, 844],
] as const) {
  test(`on a phone of ${width}x${height}, the object is in sight when a key is pressed`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height });
    await page.addInitScript(noGraphics);
    await page.goto(`${product.base}/`);
    const box = page.locator("[data-box]");
    for (const name of ["A real bug", "Try to merge", "Fix the bug", "Merge"]) {
      await page.evaluate(() => scrollTo({ top: 600, behavior: "instant" }));
      await page.getByRole("button", { name, exact: true }).click();
      await expect(box).toBeInViewport({ ratio: 0.97 });
    }
  });
}

/**
 * With the object in 3D. Where the processor draws it, a single picture can take seconds, so
 * the window is small and each step has time.
 */
const openDrawn = async (page: Page): Promise<void> => {
  page.setDefaultTimeout(30_000);
  await page.setViewportSize({ width: 320, height: 568 });
  await page.addInitScript(anyGraphics);
  await page.addInitScript(watchGraphics);
  await page.goto(`${product.base}/`);
  await expect(page.locator("[data-stage]")).toHaveAttribute(
    "data-shows",
    "frame",
    { timeout: 60_000 },
  );
};

test("a locked lever stays where it is, and a free one goes over", async ({
  page,
}) => {
  test.setTimeout(180_000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  const problems: string[] = [];
  page.on("pageerror", ({ message }) => problems.push(message));
  await openDrawn(page);
  await expect(page.locator("[data-still]")).toBeHidden({ timeout: 30_000 });
  const canvas = page.locator("[data-stage] canvas");
  const picture = async () => {
    await atRest(page);
    return canvas.screenshot();
  };
  const pull = page.locator("[data-pull]");
  const locked = await picture();
  await pull.click();
  expect((await picture()).equals(locked), "No: nothing moved").toBe(true);
  await page.getByRole("button", { name: "Fixed" }).click();
  const free = await picture();
  expect(free.equals(locked), "another review").toBe(false);
  await pull.click();
  expect((await picture()).equals(free), "Yes: it went over").toBe(false);
  expect(problems).toEqual([]);
});

test("nothing is drawn out of sight, and it catches up when it is seen", async ({
  page,
}) => {
  test.setTimeout(180_000);
  await openDrawn(page);
  await page.evaluate(() => scrollTo({ top: 3000, behavior: "instant" }));
  const before = await atRest(page);
  // By script: a real press would scroll to the key first.
  await page.evaluate(() =>
    document.querySelector<HTMLElement>('[data-pick="fixed"]')!.click(),
  );
  await page.evaluate(() => scrollTo({ top: 3000, behavior: "instant" }));
  const draws = await drawsOf(page);
  await page.waitForTimeout(1500);
  expect(await drawsOf(page), "out of sight").toBe(draws);
  await page.evaluate(() => scrollTo({ top: 0, behavior: "instant" }));
  await expect
    .poll(() => drawsOf(page), { timeout: 20_000 })
    .toBeGreaterThan(before);
});

test("everything is given back when you leave the page", async ({ page }) => {
  test.setTimeout(180_000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await openDrawn(page);
  expect((await contextsOf(page)).alive).toBe(1);
  await page.getByRole("link", { name: "The story behind it" }).click();
  await expect(page.locator("[data-drawn]")).toBeAttached({
    timeout: 60_000,
  });
  // The same document went on, so the first one is still known, and must be gone.
  expect(await contextsOf(page)).toEqual({ all: 2, alive: 1 });
  await page.getByRole("link", { name: "Go to the levers" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.locator("[data-stage]")).toHaveAttribute(
    "data-shows",
    "frame",
    { timeout: 60_000 },
  );
  expect(await contextsOf(page)).toEqual({ all: 3, alive: 1 });
});

test("the review stays while somebody reads", async ({ page }) => {
  test.setTimeout(180_000);
  await openDrawn(page);
  await page.waitForTimeout(6000);
  await expect(
    page.getByRole("button", { name: "A made-up line" }),
  ).toHaveAttribute("aria-pressed", "true", { timeout: 30_000 });
});

test("a key that is pressed before the script arrives still counts", async ({
  page,
}) => {
  let release = (): void => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  await page.route(/Stage\.astro.*\.js$/u, async (route) => {
    await held;
    await route.continue();
  });
  await page.goto(`${product.base}/`, { waitUntil: "commit" });
  await page.getByRole("button", { name: "Half of it read" }).click();
  const got = page.locator("[data-got]");
  await expect(got).toContainText("There is no such line");
  release();
  await expect(got).toContainText("Three of seven lines");
});

test("the focus goes down the page on a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.addInitScript(noGraphics);
  await page.goto(`${product.base}/`);
  const heights = await page
    .locator("[data-stage] :is(a, button):visible")
    .evaluateAll((all) =>
      all.map((one) => Math.round(one.getBoundingClientRect().top)),
    );
  expect(heights.length).toBeGreaterThan(10);
  expect(heights).toEqual(heights.toSorted((a, b) => a - b));
});

test("a screen reader hears the question first, and where each lever is", async ({
  page,
}) => {
  await page.addInitScript(noGraphics);
  await page.goto(`${product.base}/`);
  const stage = page.locator("[data-stage]");
  const text = (await stage.innerText()).replaceAll(/\s+/gu, " ");
  expect(text.indexOf("Can this")).toBeLessThan(text.indexOf("a row of steel"));
  const levers = stage.locator("[data-check]");
  await expect(levers).toHaveText([
    /Read\s+\(Coverage\)\s+7 of 7\s+The lever is over\./u,
    /Quote\s+\(Evidence\)\s+not there\s+The lever is back\./u,
    /^\s*Issue\s+not given\s+The lever is over\.\s*$/u,
    /^\s*Findings\s+unknown\s+The lever is back\.\s*$/u,
  ]);
  await page.getByRole("button", { name: "Fixed" }).click();
  await expect(levers.nth(1)).toContainText("The lever is over.");
});

test("says that only a required check holds a merge, and where to set it up", async ({
  page,
}) => {
  await page.goto(`${product.base}/`);
  const link = page.getByRole("link", { name: "a required check" });
  await expect(link).toBeVisible();
  await link.click();
  await expect(
    page.getByRole("heading", { name: "Let it stop a merge" }),
  ).toBeInViewport();
});

import { expect, test } from "@playwright/test";

import { BOXES, LEVER, project, SIZE } from "../pages/_signature/frame/layout";
import type { Point } from "../pages/_signature/frame/layout";
import { product } from "../product";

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

/** Brave, Chrome without a graphics card and some phones get no canvas that draws fast. */
const noGraphics = (): void => {
  const { getContext } = HTMLCanvasElement.prototype;
  HTMLCanvasElement.prototype.getContext = function (
    this: HTMLCanvasElement,
    kind: string,
    options?: unknown,
  ) {
    return kind.startsWith("webgl")
      ? null
      : Reflect.apply(getContext, this, [kind, options]);
  } as HTMLCanvasElement["getContext"];
};

/** The processor may draw here, so that a test sees the object on every computer. */
const anyGraphics = (): void => {
  const { getContext } = HTMLCanvasElement.prototype;
  HTMLCanvasElement.prototype.getContext = function (
    this: HTMLCanvasElement,
    kind: string,
    options?: object,
  ) {
    const all = { ...options, failIfMajorPerformanceCaveat: false };
    const context = Reflect.apply(getContext, this, [kind, all]);
    if (!(context instanceof WebGL2RenderingContext)) return context;
    // The name of the graphics card stays unknown.
    const { getExtension } = context;
    context.getExtension = ((name: string) =>
      name === "WEBGL_debug_renderer_info"
        ? null
        : Reflect.apply(getExtension, context, [
            name,
          ])) as typeof context.getExtension;
    return context;
  } as HTMLCanvasElement["getContext"];
};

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
  await expect(status).toContainText("It is locked. There is no such line");
  await page.getByRole("button", { name: "Send it back" }).click();
  await expect(status).toContainText("An important finding is open");
  await page.getByRole("button", { name: "Fix the bug" }).press("Enter");
  await expect(status).toContainText("Yes.");
  await expect(pull).toBeFocused();
  await expect(pull).toHaveText("Merge");
  await pull.press("Enter");
  await expect(status).toContainText("the pull was yours");
});

/** Along the lower edge, the two lines of code and the heads of the levers. */
const OUTLINE: readonly Point[] = [
  ...Array.from({ length: 21 }, (_, index): Point => {
    const x = SIZE.left + ((SIZE.right - SIZE.left) * index) / 20;
    return [x, SIZE.floor, SIZE.front];
  }),
  ...Array.from({ length: 21 }, (_, index): Point => {
    const x = SIZE.left + ((SIZE.right - SIZE.left) * index) / 20;
    return [x, SIZE.top, 8.1];
  }),
  ...LEVER.x.map((x): Point => [x, 11, -6]),
];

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
          ".desk > *, .words > *, .maker, header a, header button",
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

test("the object takes the place of its picture, and rests", async ({
  page,
}) => {
  test.setTimeout(90_000);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.addInitScript(anyGraphics);
  const problems: string[] = [];
  page.on("pageerror", ({ message }) => problems.push(message));
  await page.goto(`${product.base}/`);
  const stage = page.locator("[data-stage]");
  await expect(stage).toHaveAttribute("data-shows", "frame", {
    timeout: 60_000,
  });
  await expect(page.locator("[data-still]")).toBeHidden();
  const canvas = stage.locator("canvas");
  const first = await canvas.screenshot();
  expect(await canvas.screenshot()).toEqual(first);
  await page.getByRole("button", { name: "Fixed" }).click();
  await expect
    .poll(async () => (await canvas.screenshot()).equals(first), {
      timeout: 20_000,
    })
    .toBe(false);
  expect(problems).toEqual([]);
});

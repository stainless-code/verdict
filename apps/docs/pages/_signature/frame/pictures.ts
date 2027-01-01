/**
 * Makes the pictures of the object: the ones that stand in its place until it is drawn, and
 * the ones for shared links. Build the site, start `bun run preview --port 4321`, and then
 * run `bun run pictures`, with BROWSER_PATH if Playwright has no browser with graphics.
 */
import { mkdirSync } from "node:fs";
import { join } from "node:path";

import { chromium } from "@playwright/test";
import type { Page } from "@playwright/test";
import sharp from "sharp";

import { product } from "../../../product";

const SITE = `${process.env.SITE ?? "http://localhost:4321"}${product.base}`;
const here = import.meta.dirname;
const shared = join(here, "../../../public");

const browser = await chromium.launch({
  executablePath: process.env.BROWSER_PATH,
  args: ["--use-angle=metal", "--enable-gpu"],
});

interface Shot {
  route: string;
  theme: "dark" | "light";
  width: number;
  height: number;
  scale: number;
}

const open = async (shot: Shot): Promise<Page> => {
  const context = await browser.newContext({
    viewport: { width: shot.width, height: shot.height },
    colorScheme: shot.theme,
    deviceScaleFactor: shot.scale,
    reducedMotion: "reduce",
  });
  const page = await context.newPage();
  await page.goto(SITE + shot.route);
  await page
    .locator('[data-shows="frame"], [data-drawn]')
    .first()
    .waitFor({ timeout: 20_000 });
  return page;
};

/** Only what the canvas draws, on nothing. */
const cutOut = async (shot: Shot, box: string): Promise<Buffer> => {
  const page = await open(shot);
  await page.addStyleTag({
    content: `*, *::before, *::after { background: none !important; box-shadow: none !important; }
      body * { visibility: hidden !important; }
      canvas { visibility: visible !important; }`,
  });
  const clip = await page.locator(box).first().boundingBox();
  const picture = await page.screenshot({ clip: clip!, omitBackground: true });
  await page.context().close();
  return picture;
};

mkdirSync(shared, { recursive: true });
for (const theme of ["light", "dark"] as const) {
  const home = { route: "/", theme };
  const files = {
    [`still-wide-${theme}`]: await cutOut(
      { ...home, width: 1440, height: 900, scale: 2 },
      "[data-box]",
    ),
    [`still-narrow-${theme}`]: await cutOut(
      { ...home, width: 430, height: 900, scale: 2.5 },
      "[data-box]",
    ),
    [`story-${theme}`]: await cutOut(
      { route: "/story", theme, width: 1440, height: 900, scale: 2 },
      ".picture",
    ),
  };
  for (const [name, picture] of Object.entries(files)) {
    const { size } = await sharp(picture)
      .resize({ width: name.includes("narrow") ? 860 : 1440 })
      .webp({
        quality: name.includes("narrow") ? 64 : 72,
        alphaQuality: 80,
        effort: 6,
      })
      .toFile(join(here, `${name}.webp`));
    console.log(`${name}: ${Math.round(size / 1024)} kB`);
  }
}

/** A shared link shows the name, the question or the title, and the object. */
const share = async (
  name: "home" | "story",
  lines: readonly [string, string],
  answer?: readonly [string, string],
): Promise<void> => {
  const still = name === "home" ? "still-wide-light" : "story-light";
  const object = `data:image/webp;base64,${Buffer.from(
    await Bun.file(join(here, `${still}.webp`)).arrayBuffer(),
  ).toString("base64")}`;
  const page = await open({
    route: "/",
    theme: "light",
    width: 1200,
    height: 630,
    scale: 1,
  });
  await page.evaluate(
    ({ answer: said, lines: [first, second], object: source }) => {
      const words = said
        ? `<p style="position:absolute;right:56px;bottom:40px;display:flex;align-items:center;gap:18px;margin:0;font-weight:600;font-size:21px"><b style="font-size:96px;font-weight:800;letter-spacing:-.06em;line-height:.9">${said[0]}</b>${said[1]}</p>`
        : "";
      const name = document.querySelector(".lockup")!;
      for (const part of name.querySelectorAll(":scope > :not(a, .slash)"))
        part.remove();
      document.body.innerHTML = `<div style="position:relative;width:1200px;height:630px;overflow:hidden">
        <div style="position:absolute;top:28px;left:44px;z-index:1;zoom:1.25">${name.outerHTML}</div>
        <img src="${source}" style="position:absolute;top:${said ? 4 : 36}px;right:${said ? 24 : -8}px;height:${said ? 508 : 560}px">
        <h1 style="position:absolute;left:56px;bottom:40px;margin:0;font-size:${said ? 84 : 74}px;font-weight:800;letter-spacing:-.045em;line-height:.9">${first}<br><span style="color:var(--sc-ghost)">${second}</span></h1>${words}</div>`;
    },
    { answer, lines, object },
  );
  await page.waitForTimeout(400);
  const picture = await page.screenshot();
  await sharp(picture)
    .png({ palette: true, quality: 90, effort: 10 })
    .toFile(join(shared, `${name}.png`));
  await page.context().close();
};
await share(
  "home",
  ["Can this", "merge?"],
  ["No.", "There is no such line in cart.js."],
);
await share("story", ["The story", "behind<br>the levers."]);
await browser.close();

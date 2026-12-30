import type { ToolMark } from "./components/brand/drawings";

/**
 * Everything that the shell, the checks and the scripts know about this product. Another
 * tool of Stainless Code changes this file and `product.css`, and keeps the rest.
 */
export const product = {
  name: "Verdict",
  /** Its logo in `components/brand/drawings.ts`, and its folder in `public/brand`. */
  mark: "verdict" satisfies ToolMark as ToolMark,
  /** The search result of the home page, and the first line for agents. */
  description:
    "Code review with your own coding agent, on your computer. Verdict checks what it wrote against the change and says if it can merge, with the reasons.",
  package: "@stainless-code/verdict",
  /** The command that a visitor copies first. */
  install: "npm i -g @stainless-code/verdict",
  repo: "verdict",
  repository: "https://github.com/stainless-code/verdict",
  npm: "https://www.npmjs.com/package/@stainless-code/verdict",
  site: "https://stainless-code.com",
  /** Where the site is on the domain. */
  base: "/verdict",
  /** The same as in `product.css`, for places without CSS. */
  color: {
    text: { light: "#b92f1f", dark: "#ff8a7b" },
  },
  /** Words of ideas for the object on the home page. While none is chosen, no text has one. */
  notChosen:
    /\b(?:levers?|signal (?:box|frame)(?:es|s)?|semaphores?|interlock\w*|pyx|assay\w*|jur(?:y|ies|ors?)|kirkaldy\w*|testing machines?)\b/giu,
} as const;

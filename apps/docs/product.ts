import type { ToolMark } from "./components/brand/drawings";

/**
 * What a product sets. The shell, the checks and the scripts read it from here, so that
 * their files are the same in every tool of Stainless Code.
 */
export interface Product {
  name: string;
  /** Its logo in `components/brand/drawings.ts`, and its folder in `public/brand`. */
  mark: ToolMark;
  /** The search result of the home page, and the first line for agents. */
  description: string;
  package: string;
  /** The command that a visitor copies first. */
  install: string;
  repo: string;
  repository: string;
  npm: string;
  site: string;
  /** Where the site is on the domain. */
  base: string;
  /** The same as in `product.css`, for places without CSS. */
  color: { text: { light: string; dark: string } };
  /**
   * Names of the views of a page, in the order of the row that chooses one: frameworks,
   * systems or languages. Agents get a file for each. Empty for a product without them.
   */
  frameworks: readonly string[];
  /** Words that name a part written by a script, as in the comment `example: a/b`. */
  marks: readonly string[];
  /** Pages that a script writes, by the start of their address. Their words aren't checked. */
  generated: readonly string[];
  /** Files and folders of the repository that link to this site. */
  linkedFrom: readonly string[];
  /** Words of ideas for the object on the home page. While none is chosen, no text has one. */
  notChosen: RegExp;
}

export const product = {
  name: "Verdict",
  mark: "verdict",
  description:
    "Code review with your own coding agent, on your computer. Verdict checks what it wrote against the change and says if it can merge, with the reasons.",
  package: "@stainless-code/verdict",
  install: "npm i -g @stainless-code/verdict",
  repo: "verdict",
  repository: "https://github.com/stainless-code/verdict",
  npm: "https://www.npmjs.com/package/@stainless-code/verdict",
  site: "https://stainless-code.com",
  base: "/verdict",
  color: {
    text: { light: "#b92f1f", dark: "#ff8a7b" },
  },
  frameworks: [],
  marks: ["shop", "not run", "written"],
  generated: ["/reference/errors"],
  linkedFrom: ["README.md", "docs", "clients"],
  notChosen:
    /\b(?:levers?|signal (?:box|frame)(?:es|s)?|semaphores?|interlock\w*|pyx|assay\w*|jur(?:y|ies|ors?)|kirkaldy\w*|testing machines?)\b/giu,
} as const satisfies Product;

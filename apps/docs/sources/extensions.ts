import type { ContentSource } from "blume/sources";

import { docsPage } from "../docs-index.ts";
import { stagedDocSource } from "./staged-doc.ts";

export const extensionsSource = (): ContentSource =>
  stagedDocSource(docsPage("extensions.md"), "01-docs/(reference)");

import { createRequire } from "node:module";
import { join } from "node:path";

/** The released Verdict that the pages describe, or the one in `VERDICT_BIN`. */
export function verdict(): string {
  if (process.env.VERDICT_BIN) return process.env.VERDICT_BIN;
  const require = createRequire(
    join(import.meta.dirname, "../docs/package.json"),
  );
  const wrapper = require.resolve("@stainless-code/verdict/package.json");
  return createRequire(wrapper).resolve(
    `@stainless-code/verdict-${process.platform}-${process.arch}/bin/verdict`,
  );
}

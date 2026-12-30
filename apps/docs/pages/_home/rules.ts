import type { Rule } from "./scenes";

/** What the key on the plate says, in the order in which it goes round. */
export const RULE_NAMES: Record<Rule, string> = {
  critical: "Only critical",
  important: "Important or critical",
  informational: "Every finding",
};

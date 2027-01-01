/** What a visitor can do about a no, and which review comes then. */
import type { SceneId } from "../../_home/scenes";

export const NEXT: Partial<Record<SceneId, { label: string; to: SceneId }>> = {
  "made-up": { label: "Send it back", to: "real" },
  real: { label: "Fix the bug", to: "fixed" },
  "looks-good": { label: "Send it back", to: "real" },
  "half-read": { label: "Send it back", to: "real" },
};

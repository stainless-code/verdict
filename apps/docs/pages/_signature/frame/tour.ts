/** What the object shows in each chapter of its story, and from where you see it. */
import type { Point, View } from "./layout";
import type { Stand } from "./model";

export interface Stop {
  stand: Stand;
  view: View;
}

const mix = (from: number, to: number, share: number) =>
  from + (to - from) * share;
const mixPoint = (from: Point, to: Point, share: number): Point => [
  mix(from[0], to[0], share),
  mix(from[1], to[1], share),
  mix(from[2], to[2], share),
];

/** Three levers for points and one for a bolt, as a junction could have them. */
const frame = (
  isOver: readonly [boolean, boolean, boolean, boolean],
  signal: boolean,
  more: Partial<Stand> = {},
): Stand => ({
  levers: isOver.map((over) => ({ name: "Points", says: "", isOver: over })),
  last: { name: "Signal", says: "", isOver: signal },
  place: "",
  fits: true,
  sign: "",
  passed: signal,
  words: false,
  hasLines: false,
  ...more,
});

const names = ["Read", "Quote", "Issue", "Findings"];
const QUOTE = "sum += String(item.price);";
const CODE = "sum += item.price * item.quantity;";

/** Our own frame, with a quote that isn't in the file. */
const caught: Stand = {
  levers: ["7 of 7", "not there", "not given", "unknown"].map(
    (says, index) => ({
      name: names[index]!,
      says,
      isOver: index % 2 === 0,
    }),
  ),
  place: "line 4",
  quote: QUOTE,
  code: CODE,
  fits: false,
  sign: "≠",
  passed: false,
};

/** The first and the last view. There is a picture of it, see `Story.astro`. */
const START: View = { eye: [-20, 18, 54], at: [1.4, -1.4, 0], fov: 35 };

const over = true;
const back = false;

export const TOUR = {
  start: {
    stand: caught,
    view: START,
  },
  // The signal says that the way is free, and a lever is not where it belongs.
  wood: {
    stand: frame([over, back, over, over], true, { hasBars: false, wood: 1 }),
    view: { eye: [-15, 11, 30], at: [-3, 0.4, 0], fov: 33 },
  },
  order: {
    stand: frame([over, back, over, over], false),
    view: { eye: [2, 21, 29], at: [7.6, -1.6, 1.6], fov: 33 },
  },
  model: {
    stand: frame([over, over, over, over], true),
    view: { eye: [-9, 24, 38], at: [2.6, -1.8, 1], fov: 33 },
  },
  again: {
    stand: frame([over, over, back, over], true, { hasBars: false }),
    view: { eye: [30, 12, 47], at: [4.6, 0.2, -1], fov: 33 },
  },
  sum: {
    stand: frame([back, back, back, back], false, { hasBars: false }),
    view: { eye: [-46, 9, 40], at: [1, 0.4, 0], fov: 33 },
  },
  law: {
    stand: frame([over, over, back, back], false),
    view: { eye: [-10, 25, 60], at: [1.6, -1.2, 0], fov: 33 },
  },
  ours: {
    stand: caught,
    view: { eye: [-8, 12, 46], at: [-1.6, -4, 6], fov: 33 },
  },
  others: {
    stand: {
      ...caught,
      quote: CODE,
      fits: true,
      sign: "=",
      levers: ["7 of 7", "is there", "not given", "1 open"].map(
        (says, index) => ({
          name: names[index]!,
          says,
          isOver: index < 3,
        }),
      ),
    },
    view: { eye: [9, 15, 46], at: [3.6, -0.4, 0], fov: 33 },
  },
  end: {
    stand: caught,
    view: START,
  },
} as const satisfies Record<string, Stop>;
export type Chapter = keyof typeof TOUR;

/** Where the camera is between two chapters. */
export const between = (from: View, to: View, share: number): View => ({
  eye: mixPoint(from.eye, to.eye, share),
  at: mixPoint(from.at, to.at, share),
  fov: mix(from.fov, to.fov, share),
});

/** The room for the object, in shares of the window: beside the text, or above it. */
export const ROOMS = {
  /** What a view was made for: this many times as wide as it is high. */
  aspect: 1.3,
  wide: { width: 0.57, height: 0.92, x: 0.667, y: 0.52 },
  narrow: { width: 1, height: 0.42, x: 0.5, y: 0.37 },
} as const;

/** From this width on, the text stands beside the object. It is 68rem in the styles. */
export const BESIDE = 1089;

/** The same view for a window of any shape. `shift` is a share of the window. */
export const fitTo = (
  view: View,
  width: number,
  height: number,
): { view: View; shift: { x: number; y: number } } => {
  const room = width >= BESIDE ? ROOMS.wide : ROOMS.narrow;
  const aspect = (room.width * width) / (room.height * height);
  const scale = Math.max(ROOMS.aspect / aspect, 1);
  const whole = (Math.tan((view.fov * Math.PI) / 360) * scale) / room.height;
  return {
    view: { ...view, fov: (Math.atan(whole) * 360) / Math.PI },
    shift: { x: room.x - 0.5, y: room.y - 0.5 },
  };
};

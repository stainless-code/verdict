/**
 * Where the object lies on the page. The picture and the canvas fill the same box, and the
 * camera stands still in front of it, so one can take the place of the other unseen.
 */
export type Point = readonly [x: number, y: number, z: number];

export interface View {
  eye: Point;
  at: Point;
  /** Height of what the camera sees, in degrees. */
  fov: number;
}

/** The size of the object in its own units. */
export const SIZE = {
  left: -18.6,
  right: 20.4,
  floor: -8.9,
  front: 12.4,
  back: -7,
  top: -3.4,
} as const;
/** The round face at the right end. */
export const DIAL = { at: [20.6, 5.2, -4.4] as Point, radius: 4.9 };
/** Pivot and length of a lever, and how far it leans when it is back and when it is over. */
export const LEVER = {
  x: [-14.4, -7.9, -1.4, 5.1, 12.4],
  pivot: [-4.6, -3.3],
  length: 16,
  back: -0.2,
  over: 0.28,
} as const;

/** One for a page with room beside the object, one for a phone. */
export const BOXES = {
  wide: {
    aspect: 1.468,
    view: {
      eye: [-12, 16, 55],
      at: [2.31, -3.05, 0],
      fov: 30.9,
    } satisfies View,
  },
  narrow: {
    aspect: 1.528,
    view: { eye: [-6, 19, 56], at: [1.65, -2.42, 0], fov: 29.8 } satisfies View,
  },
} as const;
export type BoxName = keyof typeof BOXES;

const minus = (a: Point, b: Point): Point => [
  a[0] - b[0],
  a[1] - b[1],
  a[2] - b[2],
];
const dot = (a: Point, b: Point) => a[0] * b[0] + a[1] * b[1] + a[2] * b[2];
const cross = (a: Point, b: Point): Point => [
  a[1] * b[2] - a[2] * b[1],
  a[2] * b[0] - a[0] * b[2],
  a[0] * b[1] - a[1] * b[0],
];
const unit = (a: Point): Point => {
  const length = Math.hypot(...a);
  return [a[0] / length, a[1] / length, a[2] / length];
};

/** Where a point of the object is in the box: 0, 0 is its top left corner, 1, 1 the other. */
export const project = (
  { eye, at, fov }: View,
  aspect: number,
  point: Point,
): { x: number; y: number } => {
  const ahead = unit(minus(at, eye));
  const right = unit(cross(ahead, [0, 1, 0]));
  const up = cross(right, ahead);
  const from = minus(point, eye);
  const half = dot(from, ahead) * Math.tan((fov * Math.PI) / 360);
  return {
    x: 0.5 + dot(from, right) / half / aspect / 2,
    y: 0.5 - dot(from, up) / half / 2,
  };
};

const leverTop = (x: number, lean: number): Point => [
  x,
  LEVER.pivot[0] + Math.cos(lean) * LEVER.length,
  LEVER.pivot[1] + Math.sin(lean) * LEVER.length,
];

/** The points that stand out most, with the levers in both places. */
export const CORNERS: readonly Point[] = [
  ...[SIZE.left, SIZE.right].flatMap((x): Point[] => [
    [x, SIZE.floor, SIZE.front],
    [x, SIZE.floor, SIZE.back],
    [x, SIZE.top, SIZE.back],
  ]),
  ...LEVER.x.flatMap((x) => [leverTop(x, LEVER.back), leverTop(x, LEVER.over)]),
  ...Array.from({ length: 12 }, (_, index): Point => {
    const angle = (index / 12) * 2 * Math.PI;
    return [
      DIAL.at[0] + Math.cos(angle) * DIAL.radius,
      DIAL.at[1] + Math.sin(angle) * DIAL.radius,
      DIAL.at[2],
    ];
  }),
];

/**
 * The lower edge of the object at a share of the width of the box. The panel stands below
 * it, so this says how large the object may be.
 */
export const footAt = (name: BoxName, x: number): number => {
  const { aspect, view } = BOXES[name];
  const place = (point: Point) => project(view, aspect, point);
  const edge = [
    place([SIZE.left, SIZE.floor, SIZE.front]),
    place([SIZE.right, SIZE.floor, SIZE.front]),
    place([SIZE.right, SIZE.floor, SIZE.back]),
  ];
  const next = edge.findIndex((corner) => corner.x >= x);
  if (next === 0) return edge[0]!.y;
  if (next === -1) return edge.at(-1)!.y;
  const [a, b] = [edge[next - 1]!, edge[next]!];
  return a.y + ((b.y - a.y) * (x - a.x)) / (b.x - a.x);
};

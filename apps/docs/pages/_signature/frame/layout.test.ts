import { expect, test } from "bun:test";

import { BOXES, CORNERS, footAt, project } from "./layout";
import type { BoxName } from "./layout";
import { positionOf } from "./place";
import { between, fitTo, TOUR } from "./tour";

for (const name of Object.keys(BOXES) as BoxName[]) {
  test(`the ${name} box holds all of the object, and is filled by it`, () => {
    const { aspect, view } = BOXES[name];
    const places = CORNERS.map((corner) => project(view, aspect, corner));
    const [xs, ys] = [places.map(({ x }) => x), places.map(({ y }) => y)];
    expect(Math.min(...xs, ...ys)).toBeGreaterThan(0.02);
    expect(Math.max(...xs, ...ys)).toBeLessThan(0.98);
    expect(Math.max(...xs) - Math.min(...xs)).toBeGreaterThan(0.88);
    expect(Math.max(...ys) - Math.min(...ys)).toBeGreaterThan(0.85);
  });
}

test("what the camera looks at is in the middle", () => {
  const { aspect, view } = BOXES.wide;
  const { x, y } = project(view, aspect, view.at);
  expect(x).toBeCloseTo(0.5, 6);
  expect(y).toBeCloseTo(0.5, 6);
});

test("the lower edge rises to the right, where the panel stands", () => {
  const edge = [0.1, 0.3, 0.5, 0.7, 0.9].map((x) => footAt("wide", x));
  expect(edge).toEqual(edge.toSorted((a, b) => b - a));
  expect(edge[0]! - edge.at(-1)!).toBeGreaterThan(0.1);
});

test("between two chapters, the camera is on its way", () => {
  const [from, to] = [TOUR.start.view, TOUR.wood.view];
  expect(between(from, to, 0)).toEqual({ ...from });
  expect(between(from, to, 1).eye.map(Math.round)).toEqual([-15, 11, 30]);
  expect(between(from, to, 0.5).eye[0]).toBe((from.eye[0] + to.eye[0]) / 2);
});

test("a window that is higher than wide shows as much from left to right", () => {
  const view = TOUR.start.view;
  /** The half width that the room for the object shows, at a distance of 1. */
  const seen = (width: number, height: number, share: number) => {
    const { fov } = fitTo(view, width, height).view;
    return (Math.tan((fov * Math.PI) / 360) * width * share) / height;
  };
  const usual = seen(1440, 900, 0.57);
  expect(seen(1100, 1000, 0.57)).toBeCloseTo(usual, 6);
  expect(seen(390, 844, 1)).toBeCloseTo(usual, 6);
  expect(seen(2560, 900, 0.57)).toBeGreaterThan(usual);
});

test("the chapter is the text that is nearest to its place", () => {
  expect(positionOf([40, 900, 1800])).toBe(0);
  expect(positionOf([-450, 450, 1350])).toBe(0.5);
  expect(positionOf([-900, 0, 900])).toBe(1);
  expect(positionOf([-1900, -900, -1])).toBe(2);
});

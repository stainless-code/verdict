/**
 * The signal frame: a lever for each check, and bars that hold the last one. A bar ends in
 * a dog, and the dog bites into the slide of that lever until its own lever is over. In
 * front lie two lines: what the agent quotes, and what stands in the file.
 */
import * as THREE from "three";
import { RoundedBoxGeometry } from "three/examples/jsm/geometries/RoundedBoxGeometry.js";

import { DIAL, LEVER, SIZE } from "./layout";
import type { Pose } from "./pose";
import {
  black,
  breathe,
  cut,
  drawn,
  label,
  mesh,
  openWorkshop,
  plate,
  red,
  spring,
  turned,
} from "./steel";

const { left: LEFT, right: RIGHT, floor: FLOOR, front: FRONT, top: TOP } = SIZE;
const LONG = RIGHT - LEFT;
const MIDDLE = (LEFT + RIGHT) / 2;
const INK = "#151514";
const PALE = "#3a3a38";
const ALARM = "#c0301f";
/** Where the four bars lie in the bed. */
const ROWS = [1.5, 3.1, 4.7, 6.3];
const BAR = { width: 32.5, height: 2.05, x: LEFT + 17.3 };

/** What the object shows. The story also shows a frame without the two lines. */
export interface Stand extends Pose {
  /** On the last lever, and below it. */
  last?: { name: string; says: string; isOver: boolean };
  /** Without them there are no lines in front, as on a real frame. */
  hasLines?: boolean;
  /** Before 1856 there were none, and nothing held the last lever. */
  hasBars?: boolean;
  /** A block of wood at the foot of this lever. */
  wood?: number;
  /** Whether the small arm says anything, and which words stand beside it. */
  words?: boolean;
}

export interface Model {
  group: THREE.Group;
  /** `isNew` brings the quote in from the side. */
  show: (stand: Stand, isNew: boolean) => void;
  /** Somebody pulls at the last lever although it is held. */
  strain: () => void;
  /** Goes on, and says whether something still moves. */
  step: (seconds: number) => boolean;
  /** To the end of every movement at once. */
  jump: () => void;
  /** The part that a pointer can pull. */
  handle: THREE.Mesh;
  /** After a font has come. */
  redraw: () => void;
  dispose: () => void;
}

export const buildFrame = async (fonts: {
  body: string;
  mono: string;
}): Promise<Model> => {
  const workshop = await openWorkshop();
  await breathe();
  const { steel } = workshop;
  const bright = (options: Parameters<typeof steel>[0] = {}) =>
    steel({ roughness: 0.2, color: "#f1f0eb", scale: 1, ...options });
  const group = new THREE.Group();
  const add = <T extends THREE.Object3D>(
    part: T,
    [x, y, z]: readonly [number, number, number],
    to: THREE.Object3D = group,
  ): T => {
    part.position.set(x, y, z);
    to.add(part);
    return part;
  };
  const box = (
    [x, y, z]: readonly [number, number, number],
    radius: number,
    material: THREE.Material,
  ) => mesh(new RoundedBoxGeometry(x, y, z, 3, radius), material);

  // The body. Its front lies back, so that the lines on it catch the light.
  const low = FLOOR + 1.1;
  const edge = 8.1;
  const body = drawn(
    [
      [FRONT, FLOOR + 0.6],
      [FRONT, low],
      [edge, TOP],
      [SIZE.back, TOP],
      [SIZE.back, FLOOR + 0.6],
    ],
    LONG,
    0.2,
  );
  add(
    mesh(
      body,
      steel({ color: "#d2d0ca", roughness: 0.56, scale: 1 / 26, turned: true }),
    ),
    [MIDDLE, 0, 0],
  );
  add(box([LONG - 1.4, 0.9, 18], 0.2, black()), [MIDDLE, FLOOR + 0.45, 2.7]);

  // The bed with the slides, one for each lever.
  add(
    mesh(
      new THREE.BoxGeometry(LONG - 2.6, 0.1, 7.2),
      black({ color: "#111110", metalness: 0.3, roughness: 0.8 }),
    ),
    [MIDDLE, TOP + 0.03, 3.9],
  );
  for (const z of [0.15, 7.6]) {
    const rim = box([LONG - 1.6, 0.6, 0.5], 0.12, bright({ roughness: 0.3 }));
    add(rim, [MIDDLE, TOP + 0.2, z]);
  }
  const slides = LEVER.x.map((x, index) => {
    const shape = new THREE.Shape();
    shape.moveTo(-0.85, 4);
    if (index === LEVER.x.length - 1) {
      for (const z of ROWS) {
        shape.lineTo(-0.85, -z + 0.62);
        shape.lineTo(-0.1, -z + 0.2);
        shape.lineTo(-0.1, -z - 0.2);
        shape.lineTo(-0.85, -z - 0.62);
      }
    }
    shape.lineTo(-0.85, -8.2);
    shape.lineTo(0.85, -8.2);
    shape.lineTo(0.85, 4);
    shape.closePath();
    const geometry = new THREE.ExtrudeGeometry(shape, {
      depth: 0.3,
      bevelSize: 0.05,
      bevelThickness: 0.05,
      bevelSegments: 2,
    }).rotateX(-Math.PI / 2);
    const material = steel({
      color: "#e9e7e1",
      roughness: 0.3,
      scale: 1 / 6,
      turned: true,
    });
    return add(mesh(geometry, material), [x, TOP + 0.1, 0]);
  });
  const bars = ROWS.map((z, index) => {
    const bar = new THREE.Group();
    const from = LEVER.x[index]! + 0.2;
    const to = LEVER.x.at(-1)! - 2.1;
    const rod = box(
      [to - from, 0.42, 0.72],
      0.1,
      steel({ color: "#d4d2cc", roughness: 0.3, scale: 1 }),
    );
    add(rod, [(from + to) / 2, 0, 0], bar);
    const shape = new THREE.Shape();
    shape.moveTo(0, -0.62);
    shape.lineTo(0.85, -0.62);
    shape.lineTo(1.6, -0.2);
    shape.lineTo(1.6, 0.2);
    shape.lineTo(0.85, 0.62);
    shape.lineTo(0, 0.62);
    shape.closePath();
    const geometry = new THREE.ExtrudeGeometry(shape, {
      depth: 0.5,
      bevelSize: 0.05,
      bevelThickness: 0.05,
      bevelSegments: 2,
    }).rotateX(-Math.PI / 2);
    const light = red({ emissive: "#ff3a22", emissiveIntensity: 0 });
    add(mesh(geometry, light), [to - 0.15, -0.28, 0], bar);
    const pin = turned(
      [
        [0, 0.34],
        [0.3, 0.34],
        [0.36, 0.26],
        [0.36, 0],
      ],
      28,
    );
    add(mesh(pin, bright()), [from + 0.5, 0.14, 0], bar);
    add(bar, [0, TOP + 0.66, z]);
    return { bar, light, out: spring(0, 90, 18) };
  });

  // The curved ribs in which the levers stand.
  const [pivotY, pivotZ] = LEVER.pivot;
  {
    const radius = 4.1;
    const arc = new THREE.Shape();
    arc.absarc(0, 0, radius, 0.16, Math.PI - 0.16, false);
    arc.absarc(0, 0, radius - 1, Math.PI - 0.16, 0.16, true);
    arc.closePath();
    const rib = new THREE.ExtrudeGeometry(arc, {
      depth: 0.18,
      bevelSize: 0.04,
      bevelThickness: 0.04,
      bevelSegments: 2,
      curveSegments: 30,
    }).rotateY(Math.PI / 2);
    const places = Array.from(
      { length: Math.floor((LONG - 2) / 0.5) },
      (_, index) => LEFT + 1.2 + index * 0.5,
    ).filter((x) => LEVER.x.every((lever) => Math.abs(lever - x) >= 0.95));
    const ribs = new THREE.InstancedMesh(
      rib,
      steel({ color: "#8d8b86", roughness: 0.34, scale: 1 / 8 }),
      places.length,
    );
    const matrix = new THREE.Matrix4();
    places.forEach((x, index) =>
      ribs.setMatrixAt(index, matrix.makeTranslation(x - 0.1, pivotY, pivotZ)),
    );
    ribs.castShadow = ribs.receiveShadow = true;
    group.add(ribs);
    const core = mesh(
      new THREE.CylinderGeometry(
        radius - 0.55,
        radius - 0.55,
        LONG - 2,
        48,
        1,
        false,
        0,
        Math.PI,
      ).rotateZ(Math.PI / 2),
      black({ color: "#0d0d0c", roughness: 0.9, metalness: 0.2 }),
    );
    add(core, [MIDDLE, pivotY, pivotZ]);
  }

  await breathe();
  const levers = LEVER.x.map((x, index) => {
    const isLast = index === LEVER.x.length - 1;
    const lever = new THREE.Group();
    add(lever, [x, pivotY, pivotZ]);
    const paint = isLast
      ? red()
      : black({ color: "#242423", metalness: 0.6, roughness: 0.34 });
    const side = new THREE.Shape();
    side.moveTo(-0.95, 2);
    side.lineTo(0.95, 2);
    side.lineTo(0.62, 10.8);
    side.lineTo(-0.62, 10.8);
    side.closePath();
    const blade = new THREE.ExtrudeGeometry(side, {
      depth: 0.62,
      bevelSize: 0.09,
      bevelThickness: 0.09,
      bevelSegments: 3,
    })
      .translate(0, 0, -0.31)
      .rotateY(Math.PI / 2);
    add(mesh(blade, paint), [0, 0, 0], lever);
    const grip = turned([
      [0, 0],
      [0.6, 0],
      [0.66, 0.1],
      [0.66, 0.5],
      [0.4, 0.72],
      [0.37, 1.2],
      [0.43, 3.4],
      [0.47, 4.6],
      [0.4, 5],
      [0.2, 5.2],
      [0, 5.24],
    ]);
    add(mesh(grip, bright({ roughness: 0.14 })), [0, 10.7, 0], lever);
    // The catch behind the grip, and the rod that it lifts.
    const hook = box([0.3, 3.9, 0.3], 0.1, bright({ roughness: 0.25 }));
    add(hook, [0, 12.7, -1.15], lever).rotation.x = 0.1;
    const rod = mesh(new THREE.CylinderGeometry(0.13, 0.13, 7.8, 12), bright());
    add(rod, [0, 7, -1.12], lever).rotation.x = 0.03;
    add(box([0.5, 0.7, 1.5], 0.12, paint), [0, 10.5, -0.8], lever);
    const tag = add(new THREE.Group(), [0, 8.1, 1.05], lever);
    tag.rotation.x = -0.2;
    const badge = mesh(
      plate(5.6, 3.6, 0.34, 1.05, 0.08),
      steel({
        color: "#f1efe9",
        roughness: 0.42,
        metalness: 0.8,
        scale: 1 / 12,
      }),
    );
    const text = add(label(5.6, 3.6, 110), [0, 0, 0.185], tag);
    tag.add(badge);
    return { lever, text, swing: spring(0, 60, 14) };
  });
  const last = levers.at(-1)!;
  // Wider than the lever, for a finger. It is never drawn.
  const handle = new THREE.Mesh(new THREE.BoxGeometry(5, 16, 2));
  handle.visible = false;
  add(handle, [0, 9, 0], last.lever);

  const wood = box(
    [1.5, 1.3, 2.6],
    0.08,
    new THREE.MeshStandardMaterial({ color: "#a67c4e", roughness: 0.85 }),
  );
  wood.visible = false;
  group.add(wood);

  // The two lines, in a channel on the front.
  await breathe();
  const front = new THREE.Group();
  add(front, [0, (TOP + low) / 2, (FRONT + edge) / 2]);
  front.rotation.x = -Math.atan2(FRONT - edge, TOP - low);
  const channel = add(new THREE.Group(), [0, 0, 0], front);
  add(
    mesh(
      plate(LONG - 1.6, 4.75, 0.2, 0.4, 0.06),
      black({ color: "#141413", roughness: 0.7, metalness: 0.4 }),
    ),
    [MIDDLE, 0.05, 0.03],
    channel,
  );
  const line = (color: string, metalness: number) => {
    const bar = new THREE.Group();
    const metal = steel({ color, metalness, roughness: 0.42, scale: 1 / 20 });
    bar.add(mesh(plate(BAR.width, BAR.height, 0.5, 0.2, 0.07), metal));
    const text = add(label(BAR.width, BAR.height, 80), [0, 0, 0.256], bar);
    channel.add(bar);
    return { bar, text };
  };
  const file = line("#cfcdc7", 0.9);
  file.bar.position.set(BAR.x, -1.06, 0.25);
  const quote = line("#ffffff", 0.55);
  const glow = new THREE.MeshStandardMaterial({
    color: "#140605",
    emissive: "#ff3a22",
    emissiveIntensity: 0,
  });
  add(
    new THREE.Mesh(new THREE.BoxGeometry(BAR.width - 0.4, 1.8, 0.06), glow),
    [BAR.x, 1.12, 0.17],
    channel,
  );
  // Whether the two fit, in a round window at their end.
  const sign = add(new THREE.Group(), [RIGHT - 2.9, 0.03, 0.2], channel);
  const ring = turned(
    [
      [1.62, 0],
      [1.95, 0],
      [1.95, 0.42],
      [1.8, 0.55],
      [1.62, 0.55],
      [1.62, 0.3],
    ],
    56,
  ).rotateX(Math.PI / 2);
  sign.add(mesh(ring, bright()));
  const enamel = () =>
    new THREE.MeshStandardMaterial({ color: "#f4f2ea", roughness: 0.55 });
  const glass = new THREE.Mesh(new THREE.CircleGeometry(1.66, 48), enamel());
  add(glass, [0, 0, 0.3], sign);
  const signText = add(label(3.3, 3.3, 110), [0, 0, 0.32], sign);

  // The repeater: a small arm behind glass that shows what the signal says.
  const dial = new THREE.Group();
  add(dial, DIAL.at);
  dial.rotation.y = -0.3;
  const post = turned([
    [1.5, 0],
    [1.5, 0.5],
    [0.8, 0.9],
    [0.62, 2],
    [0.62, 7],
  ]);
  add(mesh(post, black()), [DIAL.at[0] - 0.9, TOP, DIAL.at[2] - 2]);
  const rim = turned(
    [
      [4.5, -1.1],
      [4.9, -0.9],
      [4.9, 0.55],
      [4.65, 0.85],
      [4.2, 0.85],
      [4.1, 0.5],
      [4.1, 0.1],
    ],
    96,
  ).rotateX(Math.PI / 2);
  dial.add(mesh(rim, bright({ roughness: 0.22 })));
  const back = new THREE.CylinderGeometry(4.5, 4.5, 1, 64).rotateX(Math.PI / 2);
  add(mesh(back, black()), [0, 0, -0.6], dial);
  const face = new THREE.Mesh(new THREE.CircleGeometry(4.15, 72), enamel());
  face.receiveShadow = true;
  add(face, [0, 0, 0.12], dial);
  const answer = add(label(8, 8), [0, 0, 0.15], dial);
  const arm = new THREE.Group();
  {
    const shape = new THREE.Shape();
    shape.moveTo(-0.5, -0.55);
    shape.lineTo(4.7, -0.62);
    shape.lineTo(4.7, 0.62);
    shape.lineTo(-0.5, 0.55);
    shape.closePath();
    const blade = new THREE.ExtrudeGeometry(shape, {
      depth: 0.14,
      bevelSize: 0.04,
      bevelThickness: 0.04,
    });
    arm.add(mesh(blade, red({ metalness: 0.1, roughness: 0.4 })));
    const band = new THREE.BoxGeometry(0.55, 1.16, 0.04);
    add(
      mesh(band, new THREE.MeshStandardMaterial({ color: "#f7f5ee" })),
      [3.75, 0, 0.21],
      arm,
    );
    const hub = turned(
      [
        [0, 0.3],
        [0.5, 0.3],
        [0.62, 0.15],
        [0.62, 0],
      ],
      36,
    ).rotateX(Math.PI / 2);
    add(mesh(hub, black()), [0, 0, 0.14], arm);
  }
  add(arm, [-2.1, 0.95, 0.3], dial);

  /** 1: the quote is far out to the left. */
  const away = spring(0, 42, 13);
  /** 0: it lies flat. More: it stands out, since it isn't the same line. */
  const proud = spring(0, 130, 15);
  /** 1: the arm is down, and the way is free. */
  const down = spring(0, 40, 9);
  /** 1: the bars lie in the bed. */
  const there = spring(1, 50, 14);
  const springs = [
    away,
    there,
    proud,
    down,
    ...bars.map(({ out }) => out),
    ...levers.map(({ swing }) => swing),
  ];
  let strain = 0;
  let hasGap = false;
  let shown: Stand | undefined;

  const plateText = (
    at: number,
    { name, says }: { name: string; says: string },
    isBad: boolean,
  ): void =>
    levers[at]!.text.write(`${name}/${says}/${isBad}`, (context) => {
      context.textAlign = "center";
      const size = name.length > 7 ? 1.2 : 1.36;
      const y = says ? 1.66 : 2.25;
      cut(context, name, 2.8, y, `800 ${size}px ${fonts.body}`);
      if (!says) return;
      if (isBad) {
        context.fillStyle = ALARM;
        context.beginPath();
        context.roundRect(0.55, 2, 4.5, 1.14, 0.3);
        context.fill();
        context.font = `750 .88px ${fonts.body}`;
        context.fillStyle = "#ffffff";
        context.fillText(says, 2.8, 2.88);
      } else cut(context, says, 2.8, 2.88, `650 .92px ${fonts.body}`, PALE);
    });
  const lineText = (
    { text }: typeof file,
    from: readonly [string, string],
    code: string,
    color: string,
  ): void =>
    text.write(`${from.join()}/${code}/${color}`, (context) => {
      from.forEach((word, index) =>
        cut(
          context,
          word,
          0.45,
          0.88 + index * 0.72,
          `650 .68px ${fonts.body}`,
          PALE,
        ),
      );
      cut(context, code, 3.75, 1.47, `700 1.34px ${fonts.mono}`, color);
    });

  const write = (): void => {
    if (!shown) return;
    const { levers: checks, passed, words = true } = shown;
    checks.forEach((check, index) => plateText(index, check, !check.isOver));
    const end = shown.last ?? {
      name: "Merge",
      says: passed ? "free" : "locked",
      isOver: false,
    };
    plateText(levers.length - 1, end, words && !passed);
    lineText(file, ["cart.js", shown.place], shown.code ?? "", INK);
    const isWrong = shown.quote !== undefined && !shown.fits;
    const color = isWrong ? ALARM : INK;
    lineText(quote, ["Agent", "quotes"], shown.quote ?? "", color);
    const { sign: mark } = shown;
    signText.write(mark, (context) => {
      context.textAlign = "center";
      const isLong = mark.length > 1;
      const font = `800 ${isLong ? 1.5 : 2.7}px ${fonts.body}`;
      const isGood = mark === "=";
      cut(
        context,
        mark,
        1.65,
        isLong ? 2.18 : 2.55,
        font,
        isGood ? INK : ALARM,
      );
    });
    answer.write(`${words}/${passed}`, (context) => {
      if (!words) return;
      context.textAlign = "center";
      context.font = `800 2.3px ${fonts.body}`;
      context.fillStyle = INK;
      if (passed) context.fillText("Yes", 5.15, 2.95);
      else context.fillText("No", 4, 6.5);
    });
  };

  const place = (): void => {
    const way = 1 - strain;
    const pull = strain
      ? Math.sin(Math.min(1, way * 2.2) * Math.PI) * 0.13 +
        Math.sin(strain * 46) * strain * 0.014
      : 0;
    levers.forEach(({ lever, swing }, index) => {
      const extra = index === levers.length - 1 ? pull : 0;
      const lean = (LEVER.over - LEVER.back) * swing.value;
      lever.rotation.x = LEVER.back + lean + extra;
      slides[index]!.position.z = swing.value * 1.1 + extra * 3;
    });
    for (const { bar, light, out } of bars) {
      bar.position.x = -out.value * 1.5;
      bar.position.y = TOP + 0.66 - (1 - there.value) * 1.5;
      bar.visible = there.value > 0.02;
      light.emissiveIntensity = (1 - out.value) * (0.25 + strain * 1.6);
    }
    const lift = Math.max(0, proud.value);
    quote.bar.position.set(BAR.x - away.value * 46, 1.12, 0.25 + lift * 0.75);
    quote.bar.rotation.x = -lift * 0.14;
    quote.bar.visible = away.value < 0.98;
    glow.emissiveIntensity = hasGap ? Math.min(1, lift) * 1.3 : 0;
    arm.rotation.z = -down.value * 0.82;
  };

  return {
    group,
    handle,
    show(stand, isNew) {
      shown = stand;
      const { levers: checks, passed, hasBars = true, hasLines = true } = stand;
      if (isNew && stand.quote) {
        away.value = 1;
        proud.value = 1;
      }
      away.goal = stand.quote ? 0 : 1;
      hasGap = stand.quote !== undefined && !stand.fits;
      proud.goal = hasGap ? 1.1 : 0;
      checks.forEach(({ isOver }, index) => {
        levers[index]!.swing.goal = isOver ? 1 : 0;
        bars[index]!.out.goal = isOver ? 1 : 0;
      });
      last.swing.goal = stand.last?.isOver ? 1 : 0;
      down.goal = passed ? 1 : 0;
      there.goal = hasBars ? 1 : 0;
      channel.visible = hasLines;
      wood.visible = stand.wood !== undefined;
      wood.position.set(LEVER.x[stand.wood ?? 0]!, TOP + 1.05, 1.2);
      write();
    },
    strain() {
      strain = 1;
    },
    step(seconds) {
      const moves = springs.map((part) => part.step(seconds)).some(Boolean);
      const isStrained = strain > 0;
      strain = Math.max(0, strain - seconds * 1.9);
      place();
      return moves || isStrained;
    },
    jump() {
      for (const part of springs) part.jump();
      strain = 0;
      place();
    },
    redraw() {
      for (const { text } of [...levers, file, quote]) text.forget();
      signText.forget();
      answer.forget();
      write();
    },
    dispose() {
      workshop.dispose();
      group.traverse((part) => {
        if (!(part instanceof THREE.Mesh)) return;
        part.geometry.dispose();
        const { material } = part as THREE.Mesh<
          THREE.BufferGeometry,
          THREE.Material
        >;
        for (const value of Object.values(material))
          if (value instanceof THREE.Texture) value.dispose();
        material.dispose();
      });
    },
  };
};

/** Shows another review, or the same one under another rule. The answers are recorded. */
import { RULE_NAMES } from "../../_home/rules";
import type { Rule, Scene, SceneId } from "../../_home/scenes";
import { BOXES } from "./layout";
import type { Stand } from "./model";
import { openWhenIdle } from "./open";
import { leverPlace } from "./place";
import type { Pose } from "./pose";
import type { Frame } from "./scene";

type Facts = Pick<
  Scene,
  "because" | "claim" | "id" | "said" | "signLabel" | "text"
> & {
  next?: { label: string; to: SceneId };
  poses: Record<Rule, Pose>;
};

const RULES = Object.keys(RULE_NAMES) as Rule[];
const FIRST_RULE: Rule = "important";
/** When the quote is compared, when the levers go over, and when the answer comes. */
const STEPS = [420, 800, 1150] as const;

/** A review that has just come in: nothing is compared yet. */
const before = (pose: Pose): Stand => ({
  ...pose,
  fits: true,
  sign: "",
  passed: false,
  words: false,
  levers: pose.levers.map(({ name }) => ({ name, says: "", isOver: false })),
  last: { name: "Merge", says: "", isOver: false },
});

export function startStage(stage: HTMLElement): () => void {
  const find = <T extends HTMLElement>(selector: string): T =>
    stage.querySelector<T>(selector)!;
  const facts: Facts[] = JSON.parse(find("[data-facts]").textContent!);
  const canvas = find<HTMLCanvasElement>("canvas");
  const box = find("[data-box]");
  const got = find("[data-got]");
  const next = find("[data-next]");
  const pull = find("[data-pull]");
  const stopping = new AbortController();
  const { signal } = stopping;
  const calm = matchMedia("(prefers-reduced-motion: reduce)");
  const narrow = matchMedia("(max-width: 68rem)");

  let scene = facts[0]!;
  let rule = FIRST_RULE;
  let isMerged = false;
  let frame: Frame | undefined;
  let timers: number[] = [];

  const view = () => BOXES[narrow.matches ? "narrow" : "wide"].view;
  const pose = (): Pose => scene.poses[rule];
  const stand = (): Stand =>
    isMerged
      ? { ...pose(), last: { name: "Merge", says: "merged", isOver: true } }
      : pose();

  const later = (wait: number, what: () => void): void => {
    timers.push(window.setTimeout(what, wait));
  };
  const forget = (): void => {
    for (const timer of timers) clearTimeout(timer);
    timers = [];
  };

  /** The picture shows the first review only. For another one, the words take its place. */
  const choosePicture = (): void => {
    const isFirst = scene === facts[0] && rule === FIRST_RULE && !isMerged;
    stage.dataset.shows = frame ? "frame" : isFirst ? "picture" : "facts";
  };

  const write = (): void => {
    const now = pose();
    const word = now.passed ? "Yes." : "No.";
    for (const button of stage.querySelectorAll<HTMLElement>("[data-pick]")) {
      const isIt = button.dataset.pick === scene.id;
      button.setAttribute("aria-pressed", String(isIt));
    }
    now.levers.forEach(({ says, isOver }, index) => {
      const check = stage.querySelectorAll<HTMLElement>("[data-check]")[index]!;
      check.dataset.over = String(isOver);
      check.querySelector("[data-says]")!.textContent = says;
      check.querySelector("[data-place-of-lever]")!.textContent =
        leverPlace(isOver);
    });
    find("[data-said]").textContent = scene.said;
    find("[data-claim]").textContent = scene.claim;
    find("[data-quote]").textContent = now.quote ?? "no line";
    find("[data-place]").textContent = now.place;
    find("[data-code]").textContent = now.code ?? "";
    find("[data-sign-label]").textContent = scene.signLabel;
    find("[data-about]").textContent = scene.text;
    find("[data-rule-name]").textContent = RULE_NAMES[rule];
    find("[data-value]").textContent = word;
    find("[data-because]").textContent = now.passed
      ? scene.because.yes
      : scene.because.no;
    got.dataset.passed = String(now.passed);
    pull.textContent = now.passed ? "Merge" : "Try to merge";
    next.hidden = now.passed || !scene.next;
    next.textContent = scene.next?.label ?? "";
    choosePicture();
  };
  const say = (text: string): void => {
    find("[data-say]").textContent = text;
  };
  const sayAnswer = (): void =>
    say(
      `${got.querySelector("b")!.textContent} ${find("[data-because]").textContent}`,
    );

  /** On a small screen the keys can stand where the object is out of sight. */
  const reveal = (): void => {
    const { top, bottom } = box.getBoundingClientRect();
    if (top >= 40 && bottom <= innerHeight) return;
    if (!narrow.matches) return;
    const behavior = calm.matches ? "instant" : "smooth";
    box.scrollIntoView({ behavior, block: "start" });
  };

  const play = (id: SceneId): void => {
    forget();
    scene = facts.find((fact) => fact.id === id) ?? scene;
    isMerged = false;
    write();
    got.removeAttribute("data-late");
    if (!frame || calm.matches) {
      frame?.show(stand(), { isCalm: true });
      return;
    }
    void got.offsetWidth; // Starts the animation again.
    got.setAttribute("data-late", "");
    const now = pose();
    const start = before(now);
    frame.show(start, { isNew: now.quote !== undefined });
    const compared = { ...start, fits: now.fits, sign: now.sign };
    later(STEPS[0], () => frame?.show(compared));
    later(STEPS[1], () =>
      frame?.show({ ...now, passed: false, words: false, last: start.last! }),
    );
    later(STEPS[2], () => frame?.show(stand()));
  };

  const tryToMerge = (): void => {
    forget();
    const { passed } = pose();
    if (passed) {
      isMerged = true;
      choosePicture();
      frame?.show(stand(), { isCalm: calm.matches });
      const text = "Merged. Verdict only said yes, the pull was yours.";
      find("[data-about]").textContent = text;
      return say(text);
    }
    frame?.show(stand(), { isCalm: calm.matches });
    if (!calm.matches) frame?.strain();
    const text = `The lever doesn’t move. ${scene.because.no}`;
    find("[data-about]").textContent = text;
    say(text);
  };

  const on = (button: HTMLElement, act: () => void): void =>
    button.addEventListener(
      "click",
      () => {
        act();
        reveal();
      },
      { signal },
    );
  for (const button of stage.querySelectorAll<HTMLElement>("[data-pick]")) {
    on(button, () => {
      play(button.dataset.pick as SceneId);
      sayAnswer();
    });
  }
  on(next, () => {
    if (!scene.next) return;
    play(scene.next.to);
    // The key may be gone now, and the focus with it.
    if (next.hidden) pull.focus({ preventScroll: true });
    sayAnswer();
  });
  on(pull, tryToMerge);
  on(find("[data-rule]"), () => {
    forget();
    rule = RULES[(RULES.indexOf(rule) + 1) % RULES.length]!;
    isMerged = false;
    write();
    frame?.show(stand(), { isCalm: calm.matches });
    sayAnswer();
  });
  canvas.addEventListener(
    "click",
    ({ clientX, clientY }) => {
      if (frame?.isHandle(clientX, clientY)) tryToMerge();
    },
    { signal },
  );
  canvas.addEventListener(
    "pointermove",
    ({ clientX, clientY }) => {
      const isHandle = frame?.isHandle(clientX, clientY);
      canvas.style.cursor = isHandle ? "pointer" : "";
    },
    { signal, passive: true },
  );

  // Once, a hand pulls at the locked lever, so that it is seen to hold. The review stays:
  // somebody may be reading. Whoever does anything before has found out by themselves.
  let isSeen = false;
  let isDone = false;
  const done = (): void => {
    isDone = true;
  };
  for (const name of ["pointerdown", "keydown", "wheel", "scroll"] as const)
    addEventListener(name, done, { signal, capture: true, passive: true });
  const demonstrate = (): void => {
    if (!frame || !isSeen || isDone || calm.matches) return;
    setTimeout(() => {
      if (isDone || !isSeen) return;
      done();
      frame?.strain();
    }, 900);
  };

  const watch = new IntersectionObserver(([entry]) => {
    isSeen = entry!.isIntersecting;
    frame?.rest(!isSeen);
    demonstrate();
  });
  watch.observe(box);
  narrow.addEventListener("change", () => frame?.look(view()), { signal });
  const lost = (): void => {
    frame = undefined;
    choosePicture();
  };
  void openWhenIdle(
    canvas,
    signal,
    () => ({ stand: stand(), view: view() }),
    lost,
  )
    .then((opened) => {
      if (!opened) return;
      frame = opened;
      // Somebody may have pressed a key in the meantime.
      frame.show(stand(), { isCalm: true });
      frame.look(view());
      frame.rest(!isSeen);
      frame.draw();
      choosePicture();
      demonstrate();
    })
    .catch(lost);

  const { pressed } = stage as { pressed?: HTMLElement | null };
  stage.dataset.ready = "";
  pressed?.click();

  return () => {
    stopping.abort();
    forget();
    watch.disconnect();
    frame?.dispose();
    frame = undefined;
  };
}

/** Shows another review, or the same one under another rule. The answers are recorded. */
import { RULE_NAMES } from "../../_home/rules";
import type { Answer, Rule, Scene } from "../../_home/scenes";

type Facts = Pick<Scene, "because" | "id" | "text"> & {
  answers: Record<Rule, Answer>;
};

const RULES = Object.keys(RULE_NAMES) as Rule[];

/** Starts the animations of an element again. */
function again(element: Element): void {
  for (const animation of element.getAnimations({ subtree: true })) {
    animation.cancel();
    animation.play();
  }
}

export function startStage(stage: HTMLElement): () => void {
  const find = <T extends HTMLElement>(selector: string): T =>
    stage.querySelector<T>(selector)!;
  const facts: Facts[] = JSON.parse(find("[data-facts]").textContent!);
  const got = find("[data-got]");
  const value = find("[data-value]");
  const because = find("[data-because]");
  const stopping = new AbortController();
  const { signal } = stopping;

  let scene = facts[0]!;
  let rule: Rule = "important";

  function draw(): void {
    const { checks, passed } = scene.answers[rule];
    const word = passed ? "Yes." : "No.";
    const why = passed ? scene.because.yes : scene.because.no;
    for (const view of stage.querySelectorAll<HTMLElement>("[data-view]")) {
      view.hidden = view.dataset.view !== scene.id;
    }
    for (const { id, status } of checks) {
      find(`[data-check="${id}"]`).dataset.status = status;
    }
    for (const button of stage.querySelectorAll<HTMLElement>("[data-pick]")) {
      const isIt = button.dataset.pick === scene.id;
      button.setAttribute("aria-pressed", String(isIt));
    }
    find("[data-about]").textContent = scene.text;
    find("[data-rule-name]").textContent = RULE_NAMES[rule];
    value.textContent = word;
    because.textContent = why;
    got.dataset.passed = String(passed);
    find("[data-say]").textContent = `${word} ${why}`;
    again(got);
    again(find("[data-block] .checks"));
  }

  for (const button of stage.querySelectorAll<HTMLElement>("[data-pick]")) {
    button.addEventListener(
      "click",
      () => {
        scene = facts.find(({ id }) => id === button.dataset.pick) ?? scene;
        draw();
      },
      { signal },
    );
  }
  find("[data-rule]").addEventListener(
    "click",
    () => {
      rule = RULES[(RULES.indexOf(rule) + 1) % RULES.length]!;
      draw();
    },
    { signal },
  );
  return () => stopping.abort();
}

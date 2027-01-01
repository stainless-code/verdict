/**
 * What the changelog says about a release in fewer words than its own page. A release
 * without a note shows the description of its page.
 */
export interface Note {
  headline: string;
  /** What to look at before you update, from the page of the release or `updating`. */
  before?: string;
  /** A security hole that this release closes. */
  hole?: { from: string; to: string; notice: string };
}

const ADVISORIES =
  "https://github.com/stainless-code/verdict/security/advisories";

export const NOTES: Record<string, Note> = {
  "0.14.0": {
    headline: "`verdict show` prints a finding as text",
    before: "Does a script of yours read `verdict show`? Add `--json`.",
  },
  "0.13.4": {
    headline: "A limit in dollars holds for a backtest, too",
    before:
      "Did you use `verdict backtest` with `--budget-usd`? It may have cost more than your limit.",
  },
  "0.13.3": { headline: "Reviews start sooner in a large repository" },
  "0.13.2": {
    headline: "A security hole in `verdict verify` is closed",
    hole: {
      from: "0.8.0",
      to: "0.13.1",
      notice: `${ADVISORIES}/GHSA-r2mh-gc35-9m54`,
    },
  },
  "0.13.1": {
    headline: "Every copy for your agent is checked, and a run is faster",
  },
  "0.13.0": {
    headline: "Your limit for the month counts all your repositories",
    before:
      "Your own limit is reached sooner when you use several repositories.",
  },
  "0.12.0": {
    headline: "A limit in dollars for one run",
    before:
      "Do you give Claude Code an `--output-format` of your own? Leave it out. And `monthly_budget_usd` can’t hold in CI.",
  },
  "0.11.3": {
    headline: "An unfinished review stays unfinished",
    before:
      "Is `.verdict/loop` in Git? Take it out with `git rm --cached -r .verdict/loop`.",
  },
  "0.11.2": {
    headline: "A review counts only for the code that it read",
    before:
      "Did you approve something after a new commit? When you aren’t sure, review it again.",
  },
  "0.11.1": {
    headline: "A failed run no longer counts as a review",
    before:
      "A review that a failed run left behind still counts. Run it once more.",
  },
  "0.11.0": {
    headline: "A review goes on when an agent forgets its answer",
    before:
      "Four short questions say whether there is something to do for you.",
  },
  "0.10.1": {
    headline:
      "On most systems, your agent can’t open the secret files in your repository",
    before:
      "Did you review with real keys in your repository, such as in `.env`? Replace them. And a script that takes exit code 0 of `run` for a yes has to ask `gate`.",
  },
  "0.10.0": {
    headline: "A no says what is wrong, and what to do next",
    before:
      "Fetch your open reviews again. Some findings open once more, so decide about them again.",
  },
  "0.9.1": { headline: "A new name for the VS Code extension" },
  "0.9.0": {
    headline: "No review without a sandbox, unless you allow it",
    before:
      "On Linux, install `bubblewrap`. Codex needs `--allow-agent-shell` now.",
  },
  "0.8.4": { headline: "The login of Claude Code stays hidden" },
  "0.8.3": { headline: "Verdict says when your plan has reached its limit" },
  "0.8.2": {
    headline: "Commands with a time limit end as soon as they are done",
  },
  "0.8.1": { headline: "Better hints when a review fails" },
  "0.8.0": {
    headline: "Two reviewers, and one answer: yes or no",
    before:
      "`run` costs about twice as much with two reviewers. `report --check` is called `gate --max-severity` now. Fetch open reviews again.",
  },
  "0.7.0": {
    headline: "An index of your code, and reviews in the browser",
    before:
      "Does a program of yours read `index blast-radius`? One number is an object now.",
  },
  "0.6.1": { headline: "Better texts on npm and in the docs" },
  "0.6.0": {
    headline: "Costs are kept for each model",
    before: "In `cost.json`, `models` has to be a list.",
  },
  "0.5.0": { headline: "All settings in one file" },
  "0.4.0": { headline: "One program, with nothing else to install" },
  "0.3.1": { headline: "Two small repairs for a second review" },
  "0.3.0": { headline: "Rules that Verdict remembers" },
  "0.2.0": { headline: "A limit for what a review may cost" },
  "0.1.3": { headline: "A test that takes too long is stopped" },
  "0.1.2": { headline: "The text of a pull request is never an order" },
  "0.1.1": { headline: "The version comes from one place" },
  "0.1.0": { headline: "The first release" },
};

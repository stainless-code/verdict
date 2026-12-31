import { version } from "./version";

/**
 * What each published schema describes: the file, who writes it, and what is in it.
 * `write-reference.ts` compares the names with the folder `schemas/`.
 */
interface Described {
  file: string;
  by: string;
  holds: string;
}

const REVIEW = "`.verdict/state/<review>/`";
const described = (file: string, by: string, holds: string): Described => ({
  by,
  file,
  holds,
});

export const groups: readonly {
  label: string;
  about: string;
  schemas: Record<string, Described>;
}[] = [
  {
    label: "Files that you write",
    about: "They are in `.verdict/` in your repository. Commit them.",
    schemas: {
      config: described(
        "`config.json`",
        "You, or `init`",
        "The rules for the repository. [All keys](/reference/settings)",
      ),
      recipes: described(
        "`recipes.json`",
        "You",
        "Reviews in several steps, for `run --recipe`",
      ),
      pack: described(
        "`packs/<name>/pack.json`",
        "Who made the pack",
        "[A pack of rules](/build/rule-packs)",
      ),
      lock: described(
        "`verdict.lock`",
        "`pack add` and `pack sync`",
        "The checksum of each pack",
      ),
    },
  },
  {
    label: "Files that your agent writes",
    about: `They are in ${REVIEW}. If you write an agent of your own, these are the ones to look at.`,
    schemas: {
      review: described(
        "`review.json`",
        "The reviewer",
        "The findings, with the quoted lines and what was read",
      ),
      panel: described(
        "`verification/verdicts.json`",
        "Who checks a review",
        "Yes or no to each finding, with the reason",
      ),
      validation: described(
        "`validation.json`",
        "A last check, if you want one",
        "Confirmed, weaker or rejected, for each finding",
      ),
      cost: described("`cost.json`", "The agent, or `run`", "What it has cost"),
      "drain-replies": described(
        "`drain.replies.json`",
        "The agent, for `drain`",
        "A draft for each comment",
      ),
      usage: described(
        "A file of your choice",
        "Your own script",
        "Tokens and dollars, for the variable `VERDICT_USAGE`",
      ),
    },
  },
  {
    label: "Files that Verdict writes",
    about: `They are in ${REVIEW} too. Read them, and don’t change them.`,
    schemas: {
      findings: described(
        "`findings.json`",
        "`record`, `post`, `triage`, `ingest`",
        "All findings, with their status and history",
      ),
      record: described(
        "`record.json`",
        "`record`",
        "What was checked, and with which result",
      ),
      post: described("`post.json`", "`post`", "What was posted, and where"),
      controls: described(
        "`controls.json`",
        "`fetch`",
        "The rules that count for this review",
      ),
      excluded: described(
        "`excluded.json`",
        "`fetch`",
        "Which files the reviewer didn’t get, and why",
      ),
      identity: described(
        "`identity.json`",
        "`fetch`",
        "A checksum of the change",
      ),
      author: described(
        "`author.json`",
        "`fetch`",
        "Which agent probably wrote the change, if the description says so",
      ),
      threads: described(
        "`threads.json`",
        "`fetch`, `threads`",
        "The comments on the pull request",
      ),
      "threads-resolve": described(
        "`threads-resolve.json`",
        "`threads resolve`",
        "Which comments were closed",
      ),
      selected: described(
        "`selected.json`",
        "`fetch`",
        "The findings that somebody on GitHub gave a 👍",
      ),
      drain: described(
        "`drain.json`",
        "`drain`",
        "Which comments wait for an answer",
      ),
      "drain-dryrun": described(
        "`drain.dryrun.json`",
        "`drain --post --dry-run`",
        "The answers that would be sent",
      ),
      "panel-plan": described(
        "`verification/plan.json`",
        "`run`, `panel`",
        "Who checks what",
      ),
      calibration: described(
        "`calibration.json`",
        "`calibrate`",
        "What became of the findings",
      ),
    },
  },
  {
    label: "Outside of a review",
    about: "Answers, logs and numbers.",
    schemas: {
      envelope: described(
        "What a command prints",
        "Every command with `--json`",
        "[The nine fields](/build/json)",
      ),
      journal: described(
        "`<number>.jsonl`, in your home folder",
        "Every command that writes",
        "[What was run on a review](/reference/commands/journal)",
      ),
      index: described(
        "`.verdict/index/trees/<id>.json`",
        "`index build`",
        "Functions and calls in your code",
      ),
      backtest: described(
        "`.verdict/backtest/<name>/report.json`",
        "`backtest score`",
        "How many old bugs were found",
      ),
      fixtures: described(
        "`.verdict/backtest/fixtures/report.json`",
        "`backtest fixtures`",
        "The same for the examples that come with Verdict",
      ),
      corpus: described(
        "`bench/corpus/<id>/case.json`",
        "People who work on Verdict",
        "A case of [the benchmark](/concepts/measured)",
      ),
    },
  },
];

/** What the two actions for GitHub take and give. */
export const actions = {
  action: {
    inputs: {
      version: `The version of Verdict, such as \`${version}\``,
      repository: "Owner and name of the repository",
      "pull-request": "The number of the pull request",
      "github-token":
        "A token that may read the code and write to pull requests",
      agent:
        "`claude`, `codex`, `cursor` or `opencode`. Install it in a step before. `cursor` doesn’t work on Linux",
      "allow-agent-shell":
        "`true`: accept an agent that can run commands. `codex` and `cursor` need it. A pull request could then talk it into a command on your runner",
      "allow-agent-tooling":
        "`true`: accept an agent that starts programs of its own. `cursor` needs it. They could run code from the pull request on your runner",
      "max-severity":
        "From which weight on an open finding [stops the merge](/rules#a-finding-is-open): `critical`, `important` or `informational`",
      "max-cost-usd":
        "A limit in dollars [for each run](/guides/cost#limit-one-run), such as `3`. A review that finishes over it is posted all the same, one that is stopped by it isn’t. Needs Verdict 0.12.0",
      "anthropic-api-key": "Your key. Only the step with the agent gets it",
      "openai-api-key": "The same for OpenAI",
    },
    outputs: { version: "The version that was installed" },
  },
  setup: {
    inputs: {
      version: `The version of Verdict, such as \`${version}\``,
      "require-signature":
        "`false`: go on with only a checksum when the program `cosign` isn’t there",
    },
    outputs: {
      path: "Where the program is",
      version: "The version that was installed",
    },
  },
} as const;

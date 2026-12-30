/**
 * What the list of commands says about each one, and what each page says at a glance: what
 * the command writes, whether it goes online, and whether it can start your agent.
 * Read from the source of Verdict 0.9.1. `write-commands.ts` puts it on the pages.
 */
interface About {
  /** One sentence for the list. */
  does: string;
  writes: string;
  online: string;
  agent: string;
}

const NOTHING = "Nothing";
const NO = "No";
const about = (
  does: string,
  writes: string = NOTHING,
  online: string = NO,
  agent: string = NO,
): About => ({ agent, does, online, writes });

const HOST = "Reads from your code host";

/** In the order in which you meet them. */
export const groups: readonly {
  label: string;
  commands: Record<string, About>;
}[] = [
  {
    label: "Try it",
    commands: {
      demo: about(
        "Review one change without any setup.",
        "A folder that it deletes again",
        "Reads the pull request, if you name one",
        "Yes",
      ),
    },
  },
  {
    label: "Review a change",
    commands: {
      "fetch-local": about(
        "Take a change of your own.",
        "`.verdict/state/local-<name>/`",
      ),
      fetch: about("Get a pull request.", "`.verdict/state/<number>/`", HOST),
      run: about(
        "Let your agent review it.",
        "`review.json` and its log, in the folder of the review",
        "Only your agent does",
        "Yes",
      ),
      record: about(
        "Check what the agent wrote, and store what holds.",
        "`findings.json` and `record.json`, in the folder of the review",
      ),
      gate: about(
        "Ask whether it can merge, and get a yes or a no.",
        NOTHING,
        "Reads the open comments of a pull request, except with `--live skip`",
      ),
      loop: about(
        "Review, fix and review again, without you.",
        "Your files, `.verdict/loop/`, and a review for each round",
        "Only your agent does",
        "Yes",
      ),
      panel: about(
        "Plan who checks which finding, with more than two reviewers.",
        "`verification/`, in the folder of the review",
      ),
    },
  },
  {
    label: "Look at the findings",
    commands: {
      report: about(
        "List all findings, and what they cost.",
        "Nothing, unless you name a file",
      ),
      next: about("Name the finding to look at first."),
      show: about("Print one finding in full."),
      triage: about(
        "Decide about a finding, with your reason.",
        "`findings.json`, in the folder of the review",
      ),
      risk: about("Sort all reviews by how risky the change is."),
      serve: about(
        "Open your reviews in the browser.",
        "Your decisions, except with `--read-only`",
        "Only with `--allow-post`, when you post from the page",
      ),
      dashboard: about("Open your reviews in the terminal."),
    },
  },
  {
    label: "Fix them",
    commands: {
      fix: about(
        "Print a finding as a task for your agent.",
        "`fix.json` and `fix.patch`, in the folder of the review",
      ),
      handoff: about("Print all open findings as one text."),
      verify: about(
        "Run the test that proves a fix.",
        "`verify-receipt.json`, in the folder of the review",
        "Your command could, except with `--sandbox`",
      ),
    },
  },
  {
    label: "On the pull request",
    commands: {
      ready: about(
        "Ask whether a pull request is worth a review yet.",
        NOTHING,
        HOST,
      ),
      "pr-wait": about(
        "Wait for its checks, or for its merge.",
        NOTHING,
        `${HOST}, again and again`,
      ),
      post: about(
        "Post the review.",
        "`post.json`, in the folder of the review",
        "**Posts one review**, except with `--dry-run`",
      ),
      threads: about(
        "Read its comments again, or close the ones that are done.",
        "`threads.json`, in the folder of the review",
        `${HOST}. **\`resolve\` closes comments**`,
      ),
      drain: about(
        "Answer the comments that wait.",
        "`drain.json` and the drafts, in the folder of the review",
        `${HOST}. **\`--post\` sends the answers**`,
        "Only with `--agent`",
      ),
      adopt: about(
        "Take the findings of your own review along.",
        "`findings.json`, in the folder of the pull request",
      ),
    },
  },
  {
    label: "Set it up for a repository",
    commands: {
      init: about(
        "Write the settings, and the file for your CI.",
        "`.verdict/`, and with `--ci` the file for your CI",
      ),
      config: about("Show which rules apply, and why."),
      learn: about(
        "Add a rule, or take one out.",
        "`.verdict/kb.jsonl` and rules that it suggests",
      ),
      pack: about(
        "Use a pack of rules in many repositories.",
        "`add` and `sync` write `.verdict/packs/` and `verdict.lock`",
        "Only `add` and `sync`, with Git",
      ),
      extension: about("Test a program that gives your reviewer hints."),
      ingest: about(
        "Add the results of your other scanners.",
        "`findings.json`, in the folder of the review",
      ),
      index: about(
        "Find callers, tests and owners of your code.",
        "`build` and `prune` write `.verdict/index/`",
      ),
      "check-tree": about("Stop a script when files have changed."),
    },
  },
  {
    label: "Look back",
    commands: {
      calibrate: about(
        "Compare the findings with what became of them.",
        "`calibration.json`, in the folder of the review",
        HOST,
      ),
      trend: about("Add up all reviews over time."),
      backtest: about(
        "Try a review on the bugs of last year.",
        "`.verdict/backtest/`",
        "Only your agent does",
        "Only `replay`",
      ),
      journal: about("List what was done with a review."),
    },
  },
  {
    label: "For agents and editors",
    commands: {
      skill: about(
        "Teach your agent to use Verdict.",
        "Three files in the skill folder of your agent",
      ),
      mcp: about(
        "Offer Verdict to your agent as tools.",
        "What your agent asks for, or nothing with `--read-only`",
        "When your agent asks for it",
      ),
      acp: about("Show findings in a chat program."),
      lsp: about(
        "Show findings in your editor.",
        "Your decisions, except with `--read-only`",
      ),
    },
  },
  {
    label: "The program itself",
    commands: {
      doctor: about("Check your setup.", NOTHING, HOST),
      upgrade: about(
        "Get the next version.",
        "The program",
        "Downloads the release",
      ),
      uninstall: about("Remove it.", "Deletes the program"),
    },
  },
];

export const commandsOf = Object.assign(
  {},
  ...groups.map(({ commands }) => commands),
) as Record<string, About>;

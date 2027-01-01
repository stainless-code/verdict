/**
 * The one list of pages: the header, the sidebar, and the previous and next links read it.
 * It follows what a reader chooses: what to review, with which agent, on which code host,
 * and what stops a merge.
 */
export const header = [
  { label: "Docs", path: "/", href: "/start/introduction" },
  { label: "Compare", path: "/compare" },
  { label: "Roadmap", path: "/roadmap" },
  { label: "Changelog", path: "/changelog" },
];

/** Every command, in the order in which a reader meets them. */
export const commands = [
  "demo",
  "fetch-local",
  "fetch",
  "run",
  "record",
  "gate",
  "loop",
  "panel",
  "report",
  "next",
  "show",
  "triage",
  "risk",
  "serve",
  "dashboard",
  "fix",
  "handoff",
  "verify",
  "ready",
  "pr-wait",
  "post",
  "threads",
  "drain",
  "adopt",
  "init",
  "config",
  "learn",
  "pack",
  "extension",
  "ingest",
  "index",
  "check-tree",
  "calibrate",
  "trend",
  "backtest",
  "journal",
  "skill",
  "mcp",
  "acp",
  "lsp",
  "doctor",
  "upgrade",
  "uninstall",
];

/** The page of a command. An address that ends with `index` is the one of the folder. */
export const pageOf = (command: string): string =>
  command === "index" ? "code-index" : command;

export const sidebar = [
  {
    label: "Start",
    items: [
      "/start/introduction",
      "/start/quickstart",
      "/start/install",
      "/help",
    ],
  },
  {
    label: "What you review",
    items: [
      "/review",
      "/review/your-changes",
      "/review/pull-request",
      "/review/every-pull-request",
      "/review/new-commits",
      "/review/large-changes",
      "/review/from-strangers",
    ],
  },
  {
    label: "Your agent",
    items: [
      "/agents",
      "/agents/claude-code",
      "/agents/codex",
      "/agents/opencode",
      "/agents/pi",
      "/agents/your-own",
      "/agents/run-verdict",
    ],
  },
  {
    label: "Where your code lives",
    items: [
      "/hosts",
      "/hosts/github",
      "/hosts/gitlab",
      "/hosts/forgejo",
      "/hosts/bitbucket",
      "/hosts/azure-devops",
    ],
  },
  {
    label: "What stops a merge",
    items: [
      "/rules",
      "/rules/issue-or-spec",
      "/rules/settings",
      "/rules/teach",
      "/rules/leave-out",
    ],
  },
  {
    label: "Guides",
    items: [
      "/guides/fix-and-review-again",
      "/guides/prove-a-fix",
      "/guides/sort-findings",
      "/guides/approve",
      "/guides/answer-comments",
      "/guides/second-opinion",
      "/guides/what-else-breaks",
      "/guides/issues-from-any-tracker",
      "/guides/other-scanners",
      "/guides/cost",
      "/guides/wait-for-checks",
      "/guides/see-everything",
      "/guides/in-your-editor",
      "/guides/was-it-right",
    ],
  },
  {
    label: "How it works",
    items: [
      "/concepts/one-review",
      "/concepts/evidence",
      "/concepts/sandbox",
      "/concepts/files",
      "/concepts/measured",
      "/concepts/principles",
    ],
  },
  {
    label: "Build on it",
    items: [
      "/build",
      "/build/json",
      "/build/typescript",
      "/build/go",
      "/build/another-language",
      "/build/rule-packs",
      "/build/extensions",
    ],
  },
  {
    label: "Reference",
    items: [
      "/reference/commands",
      "/reference/errors",
      "/reference/settings",
      "/reference/action",
      "/reference/schemas",
      "/reference/updating",
      "/reference/words",
    ],
  },
  {
    label: "Commands",
    items: commands.map((name) => `/reference/commands/${pageOf(name)}`),
  },
];

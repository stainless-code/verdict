/** Texts of the home page, below the first screen. */
export const ways = {
  asked: {
    title: "Just ask your agent",
    code: 'git diff | claude -p "review this"',
    text: "One line, and often enough. You get a text. Whether all of the change was read, whether a quoted line is there, and what should stop a merge is for you to find out.",
  },
  withVerdict: {
    title: "With Verdict",
    code: [
      "verdict fetch-local acme/shop work --staged",
      "verdict run acme/shop local-work --agent claude",
      "verdict record acme/shop local-work",
      "verdict gate acme/shop local-work --max-severity important",
    ].join("\n"),
    text: "The same agent reviews twice, and the second time it doesn’t know what it said before. Each quote is compared with the change, unread lines are named, and the last command ends with 0 only for a yes. It costs more, too: a full review starts your agent four times.",
  },
};

export const choices = [
  {
    title: "What you review",
    text: "Your own changes, one pull request, every pull request, or one from a stranger.",
    href: "/review",
    link: "Pick one",
  },
  {
    title: "Your agent",
    text: "Claude Code, OpenCode, pi and five more can start right away. Codex and others need your consent first.",
    href: "/agents",
    link: "Find yours",
  },
  {
    title: "Your code host",
    text: "GitHub, GitLab, Forgejo, Bitbucket, Azure DevOps, or none at all.",
    href: "/hosts",
    link: "See what works where",
  },
  {
    title: "What stops a merge",
    text: "How serious a finding has to be, unread lines, open threads, or a point of the issue.",
    href: "/rules",
    link: "Set your rule",
  },
];

export const asks = [
  {
    question: "Is my change ready?",
    code: "verdict loop",
    text: "reviews your working tree, has your agent fix what it finds, and reviews again.",
    href: "/guides/fix-and-review-again",
  },
  {
    question: "Does it do what was asked?",
    code: "--spec issue.md",
    text: "checks the change against each point of an issue. Linked GitHub issues come along.",
    href: "/rules/issue-or-spec",
  },
  {
    question: "Did the fix work?",
    code: "verdict verify",
    text: "runs your test in a clean copy, without network if you like, and keeps the result.",
    href: "/guides/prove-a-fix",
  },
  {
    question: "What did my other scanners find?",
    code: "verdict ingest",
    text: "adds results of Semgrep, CodeQL, Trivy and others, from the SARIF files that scanners write.",
    href: "/guides/other-scanners",
  },
  {
    question: "Do I have to say this every time?",
    code: "verdict learn",
    text: "turns a remark into a rule for the next review, and counts how often it was right.",
    href: "/rules/teach",
  },
  {
    question: "Would it have caught that bug?",
    code: "verdict backtest",
    text: "finds old changes that probably caused bugs, and reviews them again.",
    href: "/guides/was-it-right",
  },
];

export const steps = [
  {
    title: "Two reviewers",
    text: "Your agent reads the whole change twice, each time from the start. Then each one checks what the other found.",
  },
  {
    title: "One comparison",
    text: "Verdict looks up every quoted line. What isn’t there goes back to your agent, with the reason.",
  },
  {
    title: "Your rules",
    text: "They come from the branch that the change goes into. A pull request can’t change the rules it is judged by.",
  },
];

export const facts = [
  {
    title: "What it can’t know",
    text: "Whether a finding is right. Verdict proves that the line is there and that the change was read. The judgement stays with you.",
    href: "/concepts/evidence",
    link: "What counts as proof",
  },
  {
    title: "What your agent can’t do",
    text: "Change your files, search the web, or open the usual places for keys and logins. It can read most other files on your computer, and your repository without the files that are named like a secret, such as .env. On a Mac, the network stays open: your agent gets no tool for the web, but if it finds another way to send something out, nothing stops it.",
    href: "/concepts/sandbox",
    link: "What it can reach",
  },
  {
    title: "Where your code goes",
    text: "Your agent sends the change, and the files it reads, to the provider of its model, as it always does. Verdict has no server and collects nothing. It only talks to your code host and, when you update it, to the place you installed it from.",
    href: "/help#does-verdict-see-my-code",
    link: "Who can see your code",
  },
  {
    title: "What stays behind",
    text: "Each review is a folder of plain files in your repository. You can read them, commit some of them, and delete them.",
    href: "/concepts/files",
    link: "What Verdict writes down",
  },
  {
    title: "Where it runs",
    text: "On a Mac as it is. On Linux with bubblewrap. On Windows, only Codex has a sandbox, its own. A review there needs your consent.",
    href: "/start/install",
    link: "Install Verdict",
  },
  {
    title: "What it costs",
    text: "Verdict costs nothing: MIT licence, no account, no server. Your agent’s model does. In our trial, a full review of seven changed lines cost a bit more than 60 cents. Add --max-cost-usd to limit one review, or set a limit for the month.",
    href: "/guides/cost",
    link: "What a review costs",
  },
];

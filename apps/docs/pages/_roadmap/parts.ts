/** What is on /roadmap, in the order in which it is drawn. */
export type State = "today" | "made" | "idea";

export interface Part {
  id: string;
  /** On the drawing: a word or two. */
  name: string;
  state: State;
  question: string;
  text: string;
  /** A page of the docs, for what works today. */
  page?: string;
  /** For an idea: the page that says how to do it until then. */
  today?: string;
  /** The issue or pull request, when there is one. */
  work?: number;
}

export const STATES: Record<State, { group: string; link: string }> = {
  today: { group: "Works today", link: "Read how" },
  made: { group: "Being made", link: "Follow the work" },
  idea: { group: "Ideas", link: "Say that you need it" },
};

export const parts: Part[] = [
  {
    id: "own-changes",
    name: "Your changes",
    state: "today",
    question: "Can it look before anybody else does?",
    text: "At what you have staged, a branch, a few commits, or whole files. Without a pull request.",
    page: "/review/your-changes",
  },
  {
    id: "hosts",
    name: "Your host",
    state: "today",
    question: "Does it work where our code lives?",
    text: "On GitHub, GitLab, Forgejo, Bitbucket and Azure DevOps. It gets the change and posts one review.",
    page: "/hosts",
  },
  {
    id: "agents",
    name: "Your agent",
    state: "today",
    question: "Can I keep my coding agent?",
    text: "Verdict knows 46 by name. Four of them were tried with a real login inside the sandbox.",
    page: "/agents",
  },
  {
    id: "quotes",
    name: "Quotes",
    state: "today",
    question: "What if the agent makes something up?",
    text: "Every quoted line is looked up in the change. If it isn’t there, the finding doesn’t count.",
    page: "/concepts/evidence",
  },
  {
    id: "two",
    name: "Two reviewers",
    state: "today",
    question: "And if one of them misses it?",
    text: "Two read the change apart from each other. Then each one checks what the other found.",
    page: "/guides/second-opinion",
  },
  {
    id: "answer",
    name: "Yes or no",
    state: "today",
    question: "Can it stop a merge?",
    text: "By your rules, with the reason, on your computer or in your CI.",
    page: "/rules",
  },
  {
    id: "proof",
    name: "Proof",
    state: "today",
    question: "Is it really fixed?",
    text: "A test says so, in a clean copy without network. The result belongs to exactly that code.",
    page: "/guides/prove-a-fix",
  },
  {
    id: "sandbox",
    name: "Sandbox",
    state: "today",
    question: "Can a pull request trick my agent?",
    text: "It can try. On macOS and Linux, the agent works in a copy, without your keys.",
    page: "/concepts/sandbox",
  },
  {
    id: "editors",
    name: "Editors",
    state: "today",
    question: "Can I see it where I write?",
    text: "In VS Code, Zed, Neovim and every editor that speaks LSP. Or in the browser, or in the terminal.",
    page: "/guides/in-your-editor",
  },
  {
    id: "windows",
    name: "Windows",
    state: "idea",
    question: "Can Windows have a sandbox too?",
    text: "Today, most agents don’t start there without your consent, because nothing holds them in.",
  },
  {
    id: "more-agents",
    name: "More agents",
    state: "idea",
    question: "Will my agent work on Linux?",
    text: "Four do. For each of the others, somebody has to try whether it reaches its model from inside the sandbox.",
  },
  {
    id: "issues",
    name: "Your tracker",
    state: "idea",
    question: "Can it read the issue in my tracker?",
    text: "You would name a command that prints an issue, in your own settings, and --issue SHOP-12 would run it. So it works with every tracker, also with one that your company has built itself.",
    today: "/guides/issues-from-any-tracker",
  },
];

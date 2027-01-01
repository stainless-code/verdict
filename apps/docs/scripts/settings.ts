/**
 * Every key of the two settings files and every variable, in words. `write-reference.ts`
 * compares the names with the schema and the source of Verdict, and puts them on the page.
 */
export interface Setting {
  /** What can stand there. */
  value: string;
  /** What counts without it. */
  without?: string;
  does: string;
}
type Settings = Record<string, Setting>;

const YES_OR_NO = "`true` or `false`";
const SEVERITY = "`critical`, `important` or `informational`";
const FILES = "List of patterns, such as `src/**`";
const NUMBER = "Whole number";
const DOLLARS = "Dollars";

export const repository: readonly {
  label: string;
  about?: string;
  keys: Settings;
}[] = [
  {
    label: "The file",
    keys: {
      schema_version: { value: '`"1"`', does: "Has to be there." },
      $schema: {
        value: "Address",
        does: "For your editor. Verdict never opens it.",
      },
      default_profile: {
        value: "Name from `profiles`",
        does: "The kind of review for all files that no scope mentions.",
      },
    },
  },
  {
    label: "defaults",
    about: "What counts when the command says nothing.",
    keys: {
      "defaults.finders": {
        value: "`1` or `2`",
        without: "2",
        does: "How many reviewers read the change.",
      },
      "defaults.budget": {
        value: "`auto`, `light`, `standard` or `deep`",
        does: "How thorough a review is. `auto` looks at the change first.",
      },
      "defaults.sensitive_paths": {
        value: FILES,
        does: "Files that always get the deepest review with `auto`, on top of the built-in ones.",
      },
      "defaults.panel": {
        value: "List of models",
        does: "Who reviews and who checks, for [`panel`](/reference/commands/panel).",
      },
      "defaults.budget_usd": {
        value: DOLLARS,
        does: "`fetch` refuses when the review will probably cost more.",
      },
      "defaults.monthly_budget_usd": {
        value: DOLLARS,
        does: "`run` refuses once your reviews of this repository have cost more in this month, in all its clones and worktrees on this computer: [Set a limit](/guides/cost#set-a-limit).",
      },
      "defaults.max_bytes": {
        value: NUMBER,
        without: "512000",
        does: "How large a change may be.",
      },
      "defaults.chunk": {
        value: YES_OR_NO,
        without: "off",
        does: "Cut a change that is too large into parts.",
      },
      "defaults.effort": {
        value: "`cheap`, `standard` or `deep`",
        without: "standard",
        does: "A word for the kind of review in the table of costs. It changes nothing in the review.",
      },
      "defaults.display_min_severity": {
        value: SEVERITY,
        does: "`report` hides what is less important.",
      },
      "defaults.post_min_severity": {
        value: SEVERITY,
        does: "`post` leaves out what is less important.",
      },
      "defaults.spec_coverage_min": {
        value: "0 to 100",
        without: "80",
        does: "How many percent of [the points of an issue](/rules/issue-or-spec) the review has to answer.",
      },
      "defaults.kb_policy.min_judged": {
        value: NUMBER,
        without: "5",
        does: "How often a rule has to be judged before it can be retired.",
      },
      "defaults.kb_policy.max_fp_rate": {
        value: "0 to 1",
        without: "0.5",
        does: "A rule that is wrong more often than this is retired.",
      },
      "defaults.kb_policy.max_chars": {
        value: NUMBER,
        does: "How long the text of all rules for a review may be.",
      },
    },
  },
  {
    label: "requirements",
    about: "What stops a merge, whatever the command asks for.",
    keys: {
      "requirements.block_clauses": {
        value: "List",
        does: "Each entry is one reason to say no.",
      },
      "requirements.block_clauses[].name": {
        value: "Text",
        does: "Your name for it. The gate prints it.",
      },
      "requirements.block_clauses[].threshold": {
        value: SEVERITY,
        does: "An open finding of this weight or worse stops the merge.",
      },
      "requirements.block_clauses[].categories": {
        value:
          "`logic`, `edge-case`, `security`, `performance`, `accidental-commit`, `style`, `docs`, `other`",
        does: "Only findings of these kinds.",
      },
      "requirements.block_clauses[].paths": {
        value: FILES,
        does: "Only findings in these files.",
      },
      "requirements.require_checks": {
        value: "`no-open-above-block`, `head-current`, `no-live-threads`",
        does: "No finding open that a clause names, a review of the newest commit, no comment open.",
      },
      "requirements.require_bind": {
        value: YES_OR_NO,
        does: "An approval only counts when it was posted with `--bind`.",
      },
    },
  },
  {
    label: "scopes",
    about:
      "Other rules for some files. All entries that fit a file count together.",
    keys: {
      scopes: { value: "List", does: "One entry for each group of files." },
      "scopes[].name": { value: "Text", does: "Your name for the group." },
      "scopes[].include": { value: FILES, does: "The files of the group." },
      "scopes[].exclude": { value: FILES, does: "Files that aren’t in it." },
      "scopes[].profile": {
        value: "Name from `profiles`",
        does: "The kind of review. Not together with `defaults`.",
      },
      "scopes[].defaults": {
        value: "As above",
        does: "Without `finders`, `budget`, `sensitive_paths`, `spec_coverage_min`, `kb_policy` and the monthly limit: they count for the whole repository.",
      },
      "scopes[].requirements": {
        value: "As above",
        does: "On top of the ones for the whole repository.",
      },
    },
  },
  {
    label: "profiles",
    about: "Kinds of reviews, with names of your own.",
    keys: {
      profiles: { value: "Object", does: "One entry for each name." },
      "profiles.*.depth": {
        value: "`standard` or `deep`",
        does: "`deep` also asks for a command that proves each group of files.",
      },
      "profiles.*.checks": {
        value: "As in `require_checks`",
        does: "What has to be looked at.",
      },
      "profiles.*.max_lenses": {
        value: NUMBER,
        does: "How many extra questions the reviewer gets at most.",
      },
    },
  },
  {
    label: "trigger",
    about:
      "Which pull requests get a review. [`ready --filter`](/reference/commands/ready) reads it, and all entries have to fit.",
    keys: {
      "trigger.draft": {
        value: YES_OR_NO,
        does: "`false`: no drafts. `true`: only drafts.",
      },
      "trigger.authors": {
        value: "List of names",
        does: "Only by these people.",
      },
      "trigger.labels": {
        value: "List",
        does: "Only with one of these labels.",
      },
      "trigger.title_matches": {
        value: "Regular expression",
        does: "Only when the title fits.",
      },
      "trigger.base_branches": {
        value: "List of branches",
        does: "Only when it goes into one of them.",
      },
      "trigger.paths_include": {
        value: FILES,
        does: "Only when such a file has changed.",
      },
      "trigger.paths_exclude": {
        value: FILES,
        does: "These files don’t count when it looks for the ones above.",
      },
    },
  },
  {
    label: "rigor_policy",
    about:
      "How well a finding has to be backed before it is posted. [The five words](/concepts/evidence) are `said`, `pointed`, `walked`, `ran` and `reproduced`.",
    keys: {
      "rigor_policy.mode": {
        value: "`warn` or `gate`",
        without: "`warn`",
        does: "Only say so, or refuse to post.",
      },
      "rigor_policy.critical": {
        value: "One of the five",
        does: "The least for a critical finding.",
      },
      "rigor_policy.important": {
        value: "One of the five",
        does: "The least for an important one.",
      },
      "rigor_policy.informational": {
        value: "One of the five",
        does: "The least for a small remark.",
      },
    },
  },
  {
    label: "packs",
    about: "Which [packs of rules](/build/rule-packs) are used.",
    keys: {
      "packs.merge_builtin": {
        value: YES_OR_NO,
        without: "`true`",
        does: "Use the packs that come with Verdict.",
      },
      "packs.disable_packs": {
        value: "List of names",
        does: "Without these built-in packs.",
      },
      "packs.disable_lenses": {
        value: "List of names",
        does: "Without these built-in questions.",
      },
      "packs.disable_rules": {
        value: "List of names",
        does: "Without these built-in rules.",
      },
      "packs.org_pack.repo": {
        value: "Address of a Git repository",
        does: "The pack of your organisation, for `pack sync`.",
      },
      "packs.org_pack.ref": {
        value: "Commit, or a version such as `v1.2.3`",
        does: "Which version. A branch is refused.",
      },
      "packs.org_pack.path": {
        value: "Folder",
        does: "Where the pack is in that repository.",
      },
    },
  },
  {
    label: "The rest",
    keys: {
      "tests.draft": {
        value: "`on-reproduce` or `off`",
        without: "`on-reproduce`",
        does: "Keep the small program with which a reviewer has shown a fault.",
      },
      "verify.share": {
        value: "List of folders, such as `node_modules`",
        does: "Folders that Git ignores and that [the test of a fix](/guides/prove-a-fix) needs.",
      },
      "severity_weights.critical": {
        value: NUMBER,
        does: "Only for Verdict’s own benchmark.",
      },
      "severity_weights.important": {
        value: NUMBER,
        does: "Only for Verdict’s own benchmark.",
      },
      "severity_weights.informational": {
        value: NUMBER,
        does: "Only for Verdict’s own benchmark.",
      },
      "index.files": {
        value: NUMBER,
        without: "20000",
        does: "How many files [`index`](/reference/commands/code-index) reads.",
      },
      "index.file_bytes": {
        value: NUMBER,
        without: "1 MiB",
        does: "Larger files are left out.",
      },
      "index.tree_bytes": {
        value: NUMBER,
        without: "96 MiB",
        does: "How much it reads in all.",
      },
      "index.shards_bytes": {
        value: NUMBER,
        without: "256 MiB",
        does: "How much it keeps on your disk.",
      },
      "index.keep_trees": {
        value: NUMBER,
        without: "4",
        does: "How many versions of your code `index prune` keeps.",
      },
      "index.refs_per_file": {
        value: NUMBER,
        without: "5000",
        does: "How many calls it notes for one file.",
      },
    },
  },
];

export const personal: readonly {
  label: string;
  about?: string;
  keys: Settings;
}[] = [
  {
    label: "spend and privacy",
    about: "These are limits. A repository can’t loosen them.",
    keys: {
      "spend.budget_usd": {
        value: DOLLARS,
        does: "The most that one review may probably cost.",
      },
      "spend.monthly_budget_usd": {
        value: DOLLARS,
        does: "The most for a month, for all your repositories on this computer together. When the repository has a limit too, the one that is reached first counts: [Set a limit](/guides/cost#set-a-limit).",
      },
      "spend.require_known_estimate": {
        value: YES_OR_NO,
        does: "Refuse when nobody can say what it will cost. `run` never knows that before, so each one needs `--consent-over-budget`.",
      },
      "spend.enforce_cap": {
        value: "`false`",
        does: "`true` is refused: Verdict can’t stop an agent in the middle of a review.",
      },
      "spend.prices": {
        value: "A price for each model",
        does: "For an agent that only reports tokens, such as Codex: [What does a review cost?](/guides/cost)",
      },
      "privacy.exclusions": {
        value: FILES,
        does: "Files that no agent ever sees, in any repository.",
      },
    },
  },
  {
    label: "review",
    about:
      "The same keys as under `defaults`, except the two limits in dollars.",
    keys: {
      review: {
        value: "Object",
        does: "Counts where neither the command, a variable nor the repository says something.",
      },
    },
  },
  {
    label: "sandbox",
    about:
      "Holes in [the sandbox](/concepts/sandbox), for things that your agent needs.",
    keys: {
      "sandbox.loopback_ports": {
        value: "List of numbers",
        does: "Services on your own computer, for example a local model.",
      },
      "sandbox.egress_hosts": {
        value: "List of hosts",
        does: "On Linux: where your agent may go, besides the servers of its model.",
      },
      "sandbox.review_unix_sockets": {
        value: YES_OR_NO,
        without: "`false`",
        does: "On Linux: let the agent talk to local sockets, such as the one of Docker.",
      },
      "sandbox.verify_unix_sockets": {
        value: YES_OR_NO,
        without: "`false`",
        does: "The same for the command of `verify --sandbox`.",
      },
    },
  },
  {
    label: "agents",
    about:
      "[An agent that isn’t listed](/agents/your-own), under a name of your own.",
    keys: {
      "agents.*.binary": {
        value: "Name or path",
        does: "The program. Has to be there.",
      },
      "agents.*.args": { value: "List", does: "What comes after its name." },
      "agents.*.prompt_flag": {
        value: "Option, such as `-p`",
        does: "The option that takes the task.",
      },
      "agents.*.model_flag": {
        value: "Option, such as `--model`",
        does: "The option that takes the model.",
      },
      "agents.*.shell": {
        value: '`"none"`',
        does: "You promise that its model can’t run commands.",
      },
      "agents.*.egress_hosts": {
        value: "List of hosts",
        does: "The servers of its model. Linux needs it.",
      },
      "agents.*.state_locations": {
        value: "List of folders in your home folder",
        does: "Where it keeps its own files, and may write.",
      },
      "agents.*.install": {
        value: "Command",
        does: "Shown when the program is missing.",
      },
      "agents.*.probe_args": {
        value: "List",
        does: "Options with which it says who it is.",
      },
      "agents.*.probe_match": {
        value: "Text",
        does: "A word that has to be in that answer.",
      },
    },
  },
  {
    label: "extensions and packs",
    keys: {
      extensions: {
        value: "Object",
        does: "[Programs that give hints](/build/extensions), each with its path and checksum.",
      },
      packs: {
        value: "List of folders",
        does: "Packs of rules for all of your reviews.",
      },
    },
  },
  {
    label: "What Verdict prints and posts",
    keys: {
      "output.format": {
        value: "`text` or `json`",
        without: "`text`",
        does: "As with `--json`.",
      },
      "layout.compact": {
        value: YES_OR_NO,
        without: "`false`",
        does: "Fewer lines while it works.",
      },
      "color.mode": {
        value: "`auto`, `always` or `never`",
        without: "`auto`",
        does: "Colour for warnings.",
      },
      "publish.footer": {
        value: YES_OR_NO,
        without: "`true`",
        does: "The lines at the end of a posted review.",
      },
      "publish.attribution": {
        value: "`off`, `product` or `full`",
        without: "`product`",
        does: "Name Verdict there, or also the model.",
      },
      "publish.attribution_text": {
        value: "Text",
        does: "Your own words for that line. `{model}` stands for the model.",
      },
      "publish.overview": {
        value: YES_OR_NO,
        without: "`true`",
        does: "For a large change: a table of all files in the review.",
      },
      "publish.copyright": {
        value: "Text",
        does: "A line of your own at the end.",
      },
      "publish.logo": {
        value: YES_OR_NO,
        without: "`true`",
        does: "The logo in front of it.",
      },
      "publish.logo_url": {
        value: "Address",
        does: "Another logo.",
      },
      "publish.fix_prompt": {
        value: YES_OR_NO,
        without: "`true`",
        does: "A text for the agent of the author, with all findings.",
      },
      "publish.diagrams.structural": {
        value: YES_OR_NO,
        without: "`true`",
        does: "A drawing of what the change touches.",
      },
      "publish.diagrams.anchored": {
        value: YES_OR_NO,
        without: "`false`",
        does: "Drawings at single lines.",
      },
    },
  },
];

/** Variables that the program reads, besides the ones of your system and of other tools. */
export const variables: readonly {
  label: string;
  about?: string;
  keys: Record<string, string>;
}[] = [
  {
    label: "For a review",
    keys: {
      REVIEW_PANEL: "`defaults.panel`, with commas",
      REVIEW_MAX_BYTES: "`defaults.max_bytes`",
      REVIEW_BUDGET_USD: "`defaults.budget_usd`",
      REVIEW_KB_MIN_JUDGED: "`defaults.kb_policy.min_judged`",
      REVIEW_KB_MAX_FP_RATE: "`defaults.kb_policy.max_fp_rate`",
      REVIEW_STRICT_INPUT:
        "`1`: refuse a review with an unknown field, instead of a warning",
      REVIEW_MODEL: "The name of the model, when the agent doesn’t say it",
      VERDICT_USAGE:
        "A file with what the review has cost, when your own script starts the agent",
    },
  },
  {
    label: "For what it prints and posts",
    keys: {
      REVIEW_OUTPUT_FORMAT: "`output.format`",
      REVIEW_LAYOUT_COMPACT: "`layout.compact`",
      REVIEW_COLOR_MODE: "`color.mode`",
      REVIEW_PUBLISH_FOOTER: "`publish.footer`",
      REVIEW_PUBLISH_ATTRIBUTION: "`publish.attribution`",
      REVIEW_PUBLISH_ATTRIBUTION_TEXT: "`publish.attribution_text`",
      REVIEW_PUBLISH_COPYRIGHT: "`publish.copyright`",
      REVIEW_PUBLISH_LOGO: "`publish.logo`",
      REVIEW_PUBLISH_LOGO_URL: "`publish.logo_url`",
      REVIEW_PUBLISH_OVERVIEW: "`publish.overview`",
      REVIEW_PUBLISH_FIX_PROMPT: "`publish.fix_prompt`",
      REVIEW_PUBLISH_DIAGRAMS_STRUCTURAL: "`publish.diagrams.structural`",
      REVIEW_PUBLISH_DIAGRAMS_ANCHORED: "`publish.diagrams.anchored`",
    },
  },
  {
    label: "For your code host",
    about: "GitHub and GitLab use the login of `gh` and `glab`.",
    keys: {
      FORGEJO_HOST: "The address of your Forgejo",
      FORGEJO_TOKEN: "Its token",
      BITBUCKET_TOKEN: "A token for Bitbucket",
      BITBUCKET_USERNAME: "Or a name",
      BITBUCKET_PASSWORD: "and an app password",
      AZURE_DEVOPS_ORG: "The address of your organisation",
      AZURE_DEVOPS_EXT_PAT: "A token for Azure DevOps",
    },
  },
  {
    label: "For the installer and updates",
    keys: {
      VERDICT_INSTALL: "Where to install it",
      VERDICT_REQUIRE_SIGNATURE:
        "`1`: refuse to install when the signature can’t be checked",
      VERDICT_COSIGN: "Where the program `cosign` is",
      VERDICT_DOWNLOAD_URL: "Another place to download from",
      VERDICT_INSTALL_METHOD:
        "How it was installed, when `upgrade` guesses wrong",
      VERDICT_NPM_MANAGED: "Set by the npm package. Don’t set it yourself",
      VERDICT_MANAGED: "The same",
    },
  },
];

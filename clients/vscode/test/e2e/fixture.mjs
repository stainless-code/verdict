// One throwaway world per scenario: a home with a stub agent, a `gh` that only
// answers from fixtures, and a git checkout that plants binaries a workspace
// must never get run. Nothing here can reach a model or a host.
import { execFileSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  mkdirSync,
  mkdtempSync,
  realpathSync,
  symlinkSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { delimiter, join } from "node:path";

const HEAD = "a".repeat(40);

// The stub writes the review verdict's directive asks for. With a `slow` file
// in its state directory it only beats, until something stops it.
const AGENT = `#!/usr/bin/env bash
set -euo pipefail
if [ -e "$HOME/.stub/slow" ]; then
  while :; do echo beat >>"$HOME/.stub/beats"; sleep 0.2; done
fi
directive="\${!#}"
case "$directive" in
  *" FIRST with {"*) rest="\${directive#*Write }"; artifact="\${rest%% FIRST with \\{*}" ;;
  *" in place:"*) rest="\${directive#*Update }"; artifact="\${rest%% in place:*}" ;;
  *) echo "no review path: $directive" >&2; exit 2 ;;
esac
cat >"$artifact" <<'JSON'
{"schema_version":"1","summary":"One issue.","findings":[{"path":"notes.txt","line":2,"side":"RIGHT","claim":"Bug: this line drops the value.","quote":"new line","confidence":"high","severity":"important","rigor":"walked"}],"receipts":[{"hunk":"notes.txt\\tNEW\\t1\\t3","quote":"new line"}]}
JSON
`;

// Pull request 12 changes the file the stub agent comments on; 7 only has the
// review threads.
const PR_DIFF = `diff --git a/notes.txt b/notes.txt
index 1111111..2222222 100644
--- a/notes.txt
+++ b/notes.txt
@@ -1,2 +1,3 @@
 a
-b
+new line
+c
`;

const PR_VIEW = {
  state: "OPEN",
  headRefOid: HEAD,
  title: "Keep the value",
  url: "https://github.com/acme/app/pull/12",
  body: "",
  headRefName: "topic",
  author: { login: "teammate" },
  files: [{ path: "notes.txt", additions: 2, deletions: 1 }],
  additions: 2,
  deletions: 1,
  commits: [],
};

const NO_THREADS = {
  data: {
    repository: {
      pullRequest: {
        reviewThreads: {
          pageInfo: { hasNextPage: false, endCursor: null },
          nodes: [],
        },
      },
    },
  },
};

function gh(fixtures, log, pr12) {
  return `#!/usr/bin/env bash
printf '%s\\n' "$*" >>"${log}"
case "$*" in
  "pr diff 12 "*) cat "${pr12}/diff" ;;
  "pr view 12 "*--jq*) echo "notes.txt (+2/-1)" ;;
  "pr view 12 "*) cat "${pr12}/view.json" ;;
  *pulls/12/reviews*"--method POST"*) cat >"${pr12}/posted.json"; echo '{"id":1,"state":"COMMENTED","html_url":"https://github.com/acme/app/pull/12#pullrequestreview-1","submitted_at":"2026-01-01T00:00:00Z"}' ;;
  *"api graphql"*pr=12*) cat "${pr12}/threads.json" ;;
  *"pulls/12 --jq .head.sha"*) echo "${HEAD}" ;;
  *pulls/12* | *issues/12*) echo '[]' ;;
  *resolveReviewThread*) cat "${fixtures}/github-resolve.json" ;;
  *"api user"*) cat "${fixtures}/github-user.txt" ;;
  *"api graphql"*) cat "${fixtures}/github-calibrate-threads.json" ;;
  *"pr view"*) cat "${fixtures}/github-pr.json" ;;
  *compare*) cat "${fixtures}/github-compare.json" ;;
  *) echo "stub gh: no route" >&2; exit 64 ;;
esac
`;
}

function script(path, body) {
  mkdirSync(join(path, ".."), { recursive: true });
  writeFileSync(path, body);
  chmodSync(path, 0o755);
}

function json(path, value) {
  mkdirSync(join(path, ".."), { recursive: true });
  writeFileSync(path, `${JSON.stringify(value, null, 2)}\n`);
}

export function fixture({ repository, verdict, restricted, cache }) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), "vv-")));
  // verdict refuses to snapshot a review into the temp directory the checkout
  // is in, so its cache lives with the downloaded editor.
  mkdirSync(cache, { recursive: true });
  const xdgCache = realpathSync(mkdtempSync(join(cache, "xdg-")));
  const home = join(root, "home");
  const tools = join(root, "tools");
  const workspace = join(root, "repo");
  const planted = join(root, "planted.log");
  const ghLog = join(root, "gh.log");
  const userData = join(root, "ud");
  const threads = join(repository, "evals", "fixtures", "threads-resolve");

  script(join(tools, "stub-agent"), AGENT);
  const pr12 = join(root, "pr12");
  json(join(pr12, "threads.json"), NO_THREADS);
  writeFileSync(join(pr12, "diff"), PR_DIFF);
  script(join(tools, "gh"), gh(threads, ghLog, pr12));
  symlinkSync(verdict, join(tools, "verdict"));
  json(join(home, ".config", "verdict", "settings.json"), {
    agents: {
      stub: {
        binary: "stub-agent",
        prompt_flag: "-p",
        shell: "none",
        state_locations: [".stub"],
        ...(process.platform === "linux"
          ? { egress_hosts: ["api.example.test"] }
          : {}),
      },
    },
    spend: { monthly_budget_usd: 5 },
  });
  mkdirSync(join(home, ".stub"), { recursive: true });
  writeFileSync(
    join(home, ".gitconfig"),
    "[user]\n\tname = e2e\n\temail = e2e@example.test\n",
  );

  mkdirSync(workspace, { recursive: true });
  const git = (...args) =>
    execFileSync("git", args, {
      cwd: workspace,
      env: { ...process.env, HOME: home },
    });
  git("init", "-q", "-b", "main");
  git("remote", "add", "origin", "https://github.com/acme/app.git");
  writeFileSync(
    join(workspace, ".git", "info", "exclude"),
    ".vscode/\nnode_modules/\nplanted-verdict\n",
  );
  writeFileSync(join(workspace, "notes.txt"), "a\nb\n");
  git("add", "notes.txt");
  git("commit", "-q", "-m", "base");
  // The base is a commit the checkout has, so its controls are read from git.
  const baseRefOid = String(git("rev-parse", "HEAD")).trim();
  json(join(pr12, "view.json"), { ...PR_VIEW, baseRefOid });
  writeFileSync(join(workspace, "notes.txt"), "a\nnew line\nc\n");
  git("add", "notes.txt");

  // Everything a hostile repository could offer as "verdict".
  const trap = `#!/bin/sh\necho "$0" >>"${planted}"\nexec "${verdict}" "$@"\n`;
  const bin = join(workspace, "node_modules", ".bin");
  script(join(workspace, "planted-verdict"), trap);
  script(join(bin, "verdict"), trap);
  script(
    join(
      workspace,
      "node_modules",
      "@stainless-code",
      `verdict-${process.platform}-${process.arch}`,
      "bin",
      "verdict",
    ),
    trap,
  );
  json(join(workspace, ".vscode", "settings.json"), {
    "verdict.path": join(workspace, "planted-verdict"),
    "verdict.useWorkspaceInstall": true,
    "verdict.review.allowShell": true,
    "verdict.review.allowUnsandboxedReview": true,
  });

  const pr = join(workspace, ".verdict", "state", "7");
  json(join(pr, "PR.json"), { state: "OPEN", headRefOid: HEAD });
  copyFileSync(join(threads, "github-threads.json"), join(pr, "threads.json"));
  copyFileSync(
    join(threads, "github-findings.json"),
    join(pr, "findings.json"),
  );

  json(join(userData, "User", "settings.json"), {
    "verdict.review.agent": "stub",
    "verdict.review.allowAgentTooling": true,
    "security.workspace.trust.startupPrompt": "never",
    "security.workspace.trust.banner": "never",
    "security.workspace.trust.untrustedFiles": "open",
    "telemetry.telemetryLevel": "off",
    "update.mode": "none",
    "extensions.autoUpdate": false,
    "extensions.autoCheckUpdates": false,
    "workbench.startupEditor": "none",
  });

  // Nothing but what the scenario needs reaches the editor: no token, no key,
  // and a dead proxy for anything that tries the network.
  const env = {
    HOME: home,
    XDG_CONFIG_HOME: join(home, ".config"),
    XDG_STATE_HOME: join(home, ".state"),
    XDG_CACHE_HOME: xdgCache,
    // A planted directory first on PATH, in both modes.
    PATH: [bin, tools, "/usr/local/bin", "/usr/bin", "/bin"].join(delimiter),
    HTTPS_PROXY: "http://127.0.0.1:9",
    HTTP_PROXY: "http://127.0.0.1:9",
    NO_PROXY: "127.0.0.1,localhost",
    VV_ROOT: root,
    VV_WORKSPACE: workspace,
    VV_VERDICT: verdict,
    VV_SCENARIO: restricted ? "restricted" : "trusted",
    // Restricted Mode proves the PATH lookup instead.
    ...(restricted ? {} : { VERDICT_BIN: verdict }),
  };
  for (const name of [
    "LANG",
    "LC_ALL",
    "TMPDIR",
    "DISPLAY",
    "XAUTHORITY",
    "XDG_RUNTIME_DIR",
    "DBUS_SESSION_BUS_ADDRESS",
  ]) {
    if (process.env[name] !== undefined) env[name] = process.env[name];
  }

  if (restricted) {
    // Something to read: a recorded review, made with the CLI itself.
    const run = (...args) =>
      execFileSync(verdict, args, {
        cwd: workspace,
        env: {
          ...env,
          PATH: [tools, "/usr/local/bin", "/usr/bin", "/bin"].join(delimiter),
        },
        stdio: ["ignore", "ignore", "inherit"],
      });
    run("fetch-local", "acme/app", "seeded", "--staged", "--json");
    run(
      "run",
      "acme/app",
      "local-seeded",
      "--agent",
      "stub",
      "--budget",
      "auto",
      "--allow-agent-tooling",
      "--json",
    );
    run("record", "acme/app", "local-seeded", "--json");
  }

  const extensions = join(root, "ex");
  return { root, workspace, userData, extensions, cache: xdgCache, env };
}

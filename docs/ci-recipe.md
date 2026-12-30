# First-party CI automation recipe

A supported, copy-paste recipe that runs verdict in your own CI with your
own runner and key: fetch → agent review → post → the findings merge gate.
No hosted service, no new secrets leaving your machines — the diff goes only
to the model provider whose key you already hold. The worked example lives
at [examples/verdict-review.yml](../examples/verdict-review.yml); copy it
into your repo as `.github/workflows/verdict-review.yml`.

One command writes that file for you: `verdict init --ci github` (see the
manual's _Every PR_ section) renders every step below inline and pinned, with
your agent and key wired from repository settings. Forgejo's Actions runner
takes the same pipeline from one command: `verdict init --ci forgejo` writes
`.forgejo/workflows/verdict-review.yml`, fetches with `--provider forgejo`, and
reads `FORGEJO_HOST`/`FORGEJO_TOKEN` from the runner's own context (see the
manual's _Forgejo Actions_ section). GitLab takes the same pipeline from
`verdict init --ci gitlab`, which writes `.gitlab/ci/verdict-review.yml` and —
only when the project has no root pipeline — a minimal `.gitlab-ci.yml` that
includes it, and never touches a root pipeline you already have (see the
manual's _GitLab CI_ section; `--print` is the preview that writes nothing).
Copy the example by hand only when you want to change the shape yourself.

`--comment-trigger` is the opt-in re-run: it adds `issue_comment` to the
generated workflow, so a maintainer's `/verdict` comment on a pull request
re-runs the pipeline for that pull request. The job gate requires a comment on a
pull request from an `OWNER`, `MEMBER`, or `COLLABORATOR` whose body is exactly
`/verdict` (or starts with `/verdict `). The concurrency key has three routes:
the `pull_request` run keeps `verdict-<number>`, a `/verdict` comment gets
`verdict-comment-<number>`, and any other comment gets `verdict-noop-<run_id>` —
so a comment refreshes the review without ever canceling the required
`pull_request` check on the pull request head. Two prerequisites come from
GitHub, not verdict: the workflow file must exist on the **default branch**
before `issue_comment` fires at all, and a comment run's check reports against
that default branch commit, so it does not replace the required check. It needs
`--ci github` — the event is GitHub's — and it never checks out a pull request
head, so no fork code runs beside your secrets (see the manual's _Every PR_).

## The pipeline

1. **Install** — the `setup-verdict` action installs a pinned, signature-
   verified binary and adds it to `PATH` (set `vars.VERDICT_VERSION` to a release containing `run --agent`).
2. **Install the review skill** — `verdict skill install --agent "$VERDICT_AGENT"`
   installs the skill for the selected agent before review. An agent whose
   catalog row declares no skills directory of its own (most rows) installs
   into the shared `~/.agents/skills`: the generated step names `agents` there,
   because naming such an agent is `unknown-agent`.
3. **Fetch** — `verdict fetch <repo> <pr>` builds `.verdict/state/<pr>/` (PR record,
   `full.diff`, `toc.txt`, `roles.txt`).
4. **Readiness pre-check** — `verdict ready <repo> <pr> --check` fails fast
   when the PR is not reviewable (failing CI, open threads, draft), saving
   agent spend before the expensive steps. A requirement only the review can
   meet (such as `head-current`) does not stop it: the exit follows the
   recommendation, and `review` exits 0.
5. **Agent review** — `verdict run <repo> <pr> --agent "$VERDICT_AGENT"`
   spawns your agent once against the fetched bundle. The Action's `agent` input chooses the
   agent: it sets `VERDICT_AGENT` in the step's `env:` (one of `claude`, `codex`,
   `cursor`, `opencode` — the shipped `run --agent` table) and the `--agent`
   argument that reads it. `codex` has a shell, so it refuses `agent-has-shell`
   unless the caller sets `allow-agent-shell: true` (default `false`), which
   passes `--allow-agent-shell` to `run`: a prompt-injected diff can then make
   the agent run commands on the runner
   ([what a review agent's model can run](manual.md#what-a-review-agents-model-can-run)).
   `cursor` also needs `allow-agent-tooling: true` (default `false`), which
   passes `--allow-agent-tooling`: the agent's own tooling can then run code
   from the pull request on the runner
   ([tooling an agent starts by itself](manual.md#tooling-an-agent-starts-by-itself)).
   Without both it refuses. On a Linux runner `cursor` still refuses
   `review-sandbox-unavailable` with both, unless the review runs unsandboxed:
   it is not verified to reach its model from inside the review sandbox. The
   composite Action has no input for that, so use a macOS runner, or pass
   `--allow-unsandboxed-review` to `run` in your own workflow for pull requests
   you trust. Install that CLI on the runner in an earlier step;
   the recipe never downloads it. `run` defaults to two isolated whole-diff
   finders with opposite-finder cross-checks. Each finder reads its lean
   procedure and the pinned bundle evidence, then writes its own v1 review.
   The coordinator writes `.verdict/state/<pr>/review.json` at
   `schema_version: "2"`, bound to the execution and cross receipts.
   A missing or stale phase artifact makes the automatic execution
   `review-insufficient`, so a silent agent cannot reach `post`.
   With `--finders 1`, the single-finder contract writes one v1 review and
   refuses `no-review-artifact` or `stale-review-artifact` directly.
6. **Post** — `verdict post <repo> <pr>` validates anchors, merges
   `findings.json`, and submits exactly one review.
7. **Merge gate** — one composed exit code:
   `verdict gate <repo> <pr> --max-severity important --require-head --live auto`
   exits 0 only when no open `critical` or `important` findings stand, the fetched HEAD is
   the posted HEAD, the stored diff-coverage receipt for that HEAD attests the
   whole diff, and no live thread stands open that the store does not. One
   gate step instead of chained checks. Require this job in branch
   protection: the readiness gate saves tokens before the review, the merged
   gate blocks the merge after it. `--max-severity critical` lets `important`
   findings through; `informational` stops on every finding with a severity.
   The Action takes the same names as its `max-severity` input (default
   `important`). The input and the new default apply from the release after
   `v0.9.1`.

## Merge gating

Branch protection should require the recipe's job name (`review + merge gate` in the
example). Two of its steps have machine exits, both documented in the operator
manual. Only `gate` says whether the change can merge:

- `ready --check`: 0 a review can start (recommendation `review`), 1 `wait` or
  `nudge-author`, 2 usage, 3 tool error. A check that is still running does
  not block (`ready` exits 0); use `--wait-for build --timeout <duration>` to
  wait for it. A
  `mergeable: UNKNOWN` warning does not block either; re-run `ready` if it
  persists.
- `gate --max-severity <tier> [--require-head]`, with the `--live` and
  `--coverage` postures (defaults `auto` and `require`):
  0 every requested dimension passed (a skip is neutral), 1 a dimension
  failed or read unknown, 2 usage, 3 tool error. Its dimensions are the
  findings tier, the HEAD freshness check, the stored diff-coverage receipt,
  and the live-thread recheck — 0 no open findings at-or-above the tier (and
  HEAD-reviewed with `--require-head`, coverage attested for the same HEAD),
  1 findings, stale HEAD, a partial attestation, or an outnumbering
  live-thread set. The coverage dimension is `require` by default because the
  recipe posts before it gates: the receipt is written by then, but its
  attestation is whatever the review wrote. A review that skipped files, or
  wrote no `coverage[]` at all, fails here instead of merging — so the review
  step must produce that attestation (or every `chunks[]` entry on a chunked
  bundle). Pass `--coverage warn` as the migration while it does not: the
  dimension then reports a partial or missing attestation without failing.
  Only `open` findings count, and the advisory `verdict report` step never
  gates.

Triage or fix, then re-fetch and re-run: there is no `--force` — fetch +
triage + re-check is the recovery.

## Required versus advisory legs

A job either blocks a merge or it does not — never both, and never by
accident. Declare the split once: `ci-complete` in this repository's own
workflow carries `REQUIRED_JOBS` and `ADVISORY_JOBS`, and its `needs` list
must name exactly the union, so a new job cannot stay silently optional
(`internal/archtest` fails the build on drift). A required lane must be
literally `success`; a skip or a cancel fails it, because a skipped job
reports success to branch protection. An advisory lane only has to report a
result: it shows up red on the PR without blocking anyone. `ADVISORY_JOBS`
carries the lanes the operator has decided are not merge-blocking — `fuzz`
and `bench` today — and every other job is required, because a green,
deterministic leg belongs there whatever platform it runs on.

## Permissions and secrets

| Need                                     | Value                                     |
| ---------------------------------------- | ----------------------------------------- |
| `contents: read`, `pull-requests: write` | fetch/post plus the posted review comment |
| `GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}`  | GitHub reads and the posted review        |
| A model key (e.g. `ANTHROPIC_API_KEY`)   | your agent's key, in your repo's secrets  |

The agent step is the only place the recipe touches a model key. The key
comes from your repo's secrets into that step's environment
(`ANTHROPIC_API_KEY` above — use whatever variable your agent reads), and
`verdict run` makes no network call of its own and never proxies your key: it
spawns the agent and checks the artifact, while the model traffic is the
agent's, on your runner, to the provider whose key you already hold. No
verdict-hosted service sees the diff or the key.

`fetch-depth: 0` on checkout keeps the PR base commit in the clone: verdict
reads the review controls (`.verdict/config.json`, `.verdict/kb.jsonl`,
`.verdict/learnings.md`, `.verdict/overrides/*`, ...) from that commit with `git show <base>:<path>`, so a PR cannot edit the
rules it is judged by. When the checkout cannot supply the base (a shallow
checkout, or no checkout at all) a GitHub `fetch` reads the same base commit
through the contents API instead (`gh api repos/<owner>/<repo>/contents/<path>?ref=<base>`,
so `contents: read` is enough); other providers refuse `controls-unavailable`
(verdict never fetches the base for you). A targeted
`git fetch --depth=1 origin <base-sha>` step is the minimal alternative.
`persist-credentials: false` on checkout keeps the git credential helper
empty; `gh` authenticates from `GH_TOKEN` only. `GH_TOKEN` is scoped to the
steps that call `gh`, so the agent step never inherits the write token.

Fork PRs have no repository secrets or write-enabled `GITHUB_TOKEN`. Without
a guard, the Action fails when the review needs a model key or posting needs
write permission. That is the intended default, because a skipped review reads
as a pass. To skip fork reviews, put this condition on the `Review and gate`
Action step:

```yaml
if: github.event.pull_request.head.repo.full_name == github.repository
```

This skips the entire pipeline on forks, including `fetch`, `report`, and
`gate`. The agent and `post` steps live inside the composite Action and cannot
be gated individually by the caller. If fork reviews must block merging, use
a separate required workflow that can review forks with the appropriate
credentials.

## Pin policy

Every `uses:` in the example pins the full 40-hex commit SHA, never a
moving tag; the trailing `# vX` comment names the release the SHA resolves
to so bumps stay reviewable. Re-pin `setup-verdict` to the newest release
commit periodically. The eval suite grades this file: unpinned actions, a
placeholder agent step, and missing gate steps fail the build.

## Local counterpart

The same two gates run locally before CI burns: the pre-push probe
(`gate --max-severity important --require-head` in `.git/hooks/pre-push`) and the
readiness pre-check. See the operator manual's hook recipe and the
readiness/report gate sections.

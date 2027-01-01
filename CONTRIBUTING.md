# Contributing to Verdict

Verdict is a single Go binary (`go.mod`, no third-party runtime
dependencies) plus a TypeScript client in `clients/ts`, npm packaging
in `scripts/`, and GitHub workflows (`ci.yml`, `release.yml`,
`publish-extension.yml`, `deploy-docs.yml`, `setup-verdict.yml`).

## Development setup

Prerequisites: Go (see `go.mod`), `gh` (authed, `repo` scope), `git`,
and `bun` (frozen-lockfile installs for the root, `apps/docs` and, to work
on the TypeScript client, `clients/ts`). The eval harness also needs `jq`
(>= 1.7) and `shasum`; `install.sh` needs `shasum` or `sha256sum`.

```bash
bun install --frozen-lockfile
(cd apps/docs && bun install --frozen-lockfile)
bun install --cwd clients/ts --frozen-lockfile   # tsc, for make clients-ts
make build          # writes bin/verdict, the CLI under test
make hooks          # wires hooks/pre-commit and hooks/pre-push into git
```

`hooks/pre-commit` gates staged formatting, shell, Go, workflow, and module
files — check-only, never rewrites. `hooks/pre-push` runs the bar CI runs
(`build`, `vet`, `test`, `make cross`, `make size`, pinned `golangci-lint`, and
with node and bun `make ts-types-check`, `make clients-ts` and the links of the
docs) over the pushed range and skips it for a docs-only range;
`SKIP_PRE_PUSH=1 git push` is the escape hatch.

The hook also skips that suite for a commit you already verified in full.
`make verify-stamp` runs the same bar (`scripts/prepush-checks.sh`) and, on
success, records `<sha> <tree> <epoch>` in `<git-dir>/verdict-verified` (inside
`.git`, never committed, per worktree). A push skips only when every pushed sha
has a stamp whose tree matches **and** the working tree is clean; anything else,
including a stamp in another format, runs everything. The hook prints
`pre-push: <sha> already verified by `make verify-stamp` at <time>; skipping
the full suite` when it skips, and `VERDICT_PREPUSH_FULL=1 git push` forces the
full run. A tool that ran its own full verification stamps with one line, right
after the green run and before anything moves HEAD:
`sh scripts/verify-stamp.sh write` (it refuses a dirty tree).

Run `verdict doctor` to preflight the harness.

### Run your build as the skill

To use a checkout as your own skill install, symlink its `skills/verdict/`
directory (never the whole checkout). `git pull` then updates the skill, and
there is no updater daemon. `install-skill.sh` runs only
from a checkout and refuses anywhere else.

```bash
git clone https://github.com/stainless-code/verdict.git
cd verdict
make build
./install-skill.sh
```

`install-skill.sh` runs `doctor` first, wires `hooks/pre-commit`, and links
`skills/verdict` into the shared `~/.agents/skills` directory. An older link to
the whole checkout is migrated. It skips occupied slots, never overwrites
without `--force`, never touches a foreign `core.hooksPath`, and never re-links
an agent you removed.

```bash
./install-skill.sh --agent cursor            # link one agent
./install-skill.sh --dir ~/.foo/skills       # link any other agent's skills dir
./install-skill.sh --project ~/work/repo     # link into a repo's .agents/skills
./install-skill.sh --detect                  # standard dir plus installed agents
./install-skill.sh --all                     # every known agent
./install-skill.sh --list                    # link status, no changes
./install-skill.sh --check                   # doctor + verify links
./install-skill.sh --force --agent cursor    # replace an occupied slot
./install-skill.sh --uninstall               # remove our links (foreign files untouched)
./install-skill.sh --uninstall --agent cursor
```

`--all` links these locations (XDG and `CLAUDE_CONFIG_DIR` aware): `~/.agents`,
`~/.claude`, `~/.cursor`, `~/.config/opencode`, `~/.copilot`, `~/.gemini`,
`~/.config/goose`, `~/.qwen`, `~/.codeium/windsurf`. Re-run the script after a
rename in the tree. The binary installs its own embedded skill copy with
`verdict skill install`, which is the route for users who do not clone.

## Layout

```
verdict/
  skills/verdict/     # the Bootstrap skill copied by `npx skills add`:
    SKILL.md          #   entry point: where the Procedure lives, how to reach the binary
    NOTICE.md         #   upstream license notice
    scripts/verdict   #   POSIX shim: VERDICT_BIN, skill bin, PATH
  procedure/          # the Procedure served only by the binary:
    PROCEDURE.md      #   index of the task-scoped instructions
    prompts/          #   system, review, incremental, address, fix-ci, build, ci, grade, diagrams, subagent
    packs/            #   built-in lens pack
    references/       #   shared review references
  schemas/            # published JSON Schemas, served by `verdict skill files` at schemas/
  install.sh          # verified binary installer (macOS/Linux release asset)
  install.ps1         # verified binary installer (Windows release asset)
  install-skill.sh    # doctor-gated symlink installer for checkouts
  CHANGELOG.md        # release notes (changesets); verdict --version reads package.json
  cmd/verdict/        # the CLI entry point (usage.go holds the verb synopsis)
  internal/           # verb packages, MCP server, installers, arch tests
  pkg/verdict/        # public Go SDK
  clients/ts/         # TypeScript client (shipped as @stainless-code/verdict/client)
  scripts/verdict-complete.sh  # bash/zsh completion for verdict
  setup-verdict/      # GitHub Action that installs a pinned, verified binary
  release/            # contract.json: frozen artifact names; highlights/
  docs/manual.md      # full manual: store schema, verbs, doctrines
  docs/vision.md      # what it is and where its craft comes from
  apps/docs/          # Blume docs site (deploys to /verdict/)
  apps/examples/      # the shop in which every command on the site runs
  evals/              # hermetic eval suite (make evals)
  bin/verdict         # the built CLI (make build; gitignored)
```

## The merge bar

Every PR must clear all of these; CI enforces each one:

1. **Evals green.** `make evals` builds `bin/verdict` and runs the
   full hermetic suite against it. While iterating, run only the
   affected cases (`./evals/one.sh <case>`).
2. **Go green.** `make test-race` (`-race -shuffle=on -count=1`; CI also
   gates `go vet ./...`, `go mod verify`, `gofmt -l .` empty, and
   `govulncheck` via `make ci-go`). `make cross` builds and vets every
   `GOOS/GOARCH` pair `release/contract.json` ships, so a windows/arm64-only
   break fails here instead of in the release job. The nightly schedule also
   runs `make fuzz`; no pull request pays for it.
3. **Linter-clean.** `golangci-lint run ./...` with the repo's
   `.golangci.yml` (CI runs the pinned action once each for the files of
   Linux, Windows, and macOS: set `GOOS` to see what it sees; zero issues, no
   new `//nolint`).
4. **Formatted.** `bun fmt --check .` before pushing; fix only what it
   flags, and never reflow `procedure/prompts/` examples.
5. **A changeset when the repo's practice requires one.** See
   [Versioning](#versioning).

A PR that touches only `apps/docs/`, `apps/examples/`, `.changeset/`, `CHANGELOG.md`, or
`.github/ISSUE_TEMPLATE/` runs the format, docs-site, and audit lanes; the
fast path is decided from the diff against the PR base, and every other PR —
plus every push to `main` — runs the whole bar above. The macOS legs of the
Go, eval, and installer lanes are the exception, running only on pushes to
`main`, the nightly schedule, and `workflow_dispatch`, because GitHub caps
concurrent macOS jobs per org. They are required on the nightly run and
advisory on a `main` push or a manual dispatch, where GitHub sometimes cancels
a macOS leg it never assigned a runner; the nightly is where a real macOS
break turns the build red.

Two rules no ladder rung covers live in
[`docs/ci-and-tests.md`](docs/ci-and-tests.md): the commit-message skip-token
ban and test determinism (poll with `testenv.Until`; a timed-out test has a
race to fix, never a timeout to raise).

## Reviewing this repo with verdict

This repo commits three review controls: `.verdict/config.json` (the
`important` block clause), `.verdict/kb.jsonl` (the MUST rules from
[`docs/go-rules.md`](docs/go-rules.md)), and `.verdict/recipes.json` (the
`default` lens pipeline). Fetch and run read them from the PR base, so a
change to a control takes effect on the next review after it lands. For a
local bundle, run `make build`, then with local changes in the tree
`bin/verdict fetch-local stainless-code/verdict self` (add `--staged` to
review the index). Both read the controls from `HEAD`;
`bin/verdict run stainless-code/verdict local-self --agent claude --recipe default --print`
shows the declared pipeline without launching an agent.

Refresh the KB with the verb, never by editing the JSONL. After the MUST
rules change, append each new rule with
`bin/verdict learn --rule "<statement>" --scope "**/*.go" --provenance "docs/go-rules.md <GO-ID>" --id <lowercase-id> --rigor said`,
check it with `bin/verdict learn --status`, retire an obsolete rule with
`bin/verdict learn --retire <id> --reason "<30+ chars>"`, and commit
`.verdict/kb.jsonl` with the rules change so the next base carries it.

## Golden tests

Golden files under `testdata/` are the contract: if your change
alters golden-covered output, regenerate with `go test ./<pkg>/ -update`
(`internal/golden` and `internal/core/verify` register the flag) and
**review the diff** before committing. A regenerated golden you
cannot explain line-by-line is a red flag, not a green gate. Never
commit a golden update alongside unrelated changes.

## Store schemas

The Go store types are the source of truth and `make schemas` generates the
published schemas from them. A slice that changes what the script reads or
writes updates the matching schema plus the schema-contract fixtures in the
same commit, so `evals/cases/schema-contract.sh` proves the new shape instead
of a review finding it later.

## Versioning

Add `.changeset/<name>.md` (`patch`/`minor`/`major` + user-facing notes)
with any user-facing change. Use `patch` by default and `minor` for new verbs
or flags. While the package is on `0.x`, use `minor` for breaking envelope,
store, or API changes too — v1 requires an explicit operator decision. From
`1.0` onward, use `major` for breaking changes. Docs-only, eval-only, and
comment-only merges ship none, and shipped work is never backfilled.

Merging to `main` opens a `chore: version packages` PR. The release workflow
uses the `release` environment's GitHub App credentials for this PR only,
scoped to repository contents and pull requests so the PR's CI starts. When
there are no pending changesets, the publish branch keeps using the workflow's
`GITHUB_TOKEN`; the release tag push uses that token too. Merging the Version PR
publishes to npm (OIDC trusted publishing, no npm token) and cuts the GitHub
Release with your notes. Tags (`vX.Y.Z`) follow the releases. Store changes
within a major are additive only from `1.0` onward. The changelog is
[`CHANGELOG.md`](CHANGELOG.md), written by `changeset version`.

## Release train

One merged Version PR ships everything. `changeset git-tag` tags the bumped
version. GoReleaser builds six static binaries (`darwin`/`linux`/`windows` ×
`amd64`/`arm64`), signs `checksums.txt` (cosign keyless bundle), emits
per-archive SPDX SBOMs, and owns the GitHub Release. Its goreleaser stage
also uploads `commit.txt` — the tag's commit SHA — and refuses to report the
release complete until GitHub serves it. The release body is the
`CHANGELOG.md` section for the tagged version — `scripts/release-notes.mjs`
prints it without the changeset commit ids and `release.sh` passes it as
`--release-notes`, then reads the published body back and rewrites it with
`gh release edit` unless it already matches — so a release reads as the curated
changeset entry, not a commit list, and an empty body fails the run instead of
shipping. Then `scripts/publish-npm.mjs` publishes six
`@stainless-code/verdict-<os>-<arch>` platform packages, waits up to 30 minutes
until npm serves every one of them with the content of this build, and only then
publishes the wrapper (no postinstall, so `--ignore-scripts` installs work). npm
accepts a package minutes before it serves the file, and an install leaves out a
platform package it cannot fetch without an error. The same run renders
`dist/verdict.rb` for the `stainless-code/tap` Homebrew tap.

After a release is published, move the pins that people copy to it, in one PR:
the commit and the version in `internal/core/init/pins.go` (every CI file
`verdict init` writes), in `action.yml`, and in `examples/verdict-review.yml`.
Until then a copied workflow runs the older Action with the older defaults.
The tests hold the three equal and at the commit of their tag; they do not know
that a newer release is out.

Whatever builds with third-party npm code runs in a job with a read-only token
and no secret or OIDC identity, and hands its files to the release job. That
job installs one npm package, `@changesets/cli`: the root `package.json` names
nothing else. The `client` job compiles the TypeScript client, and
`release.sh` accepts only the `.js` and `.d.ts` file of each source in
`clients/ts/src`. No checkout keeps its credential:
[`checkout_credential_test.go`](internal/archtest/checkout_credential_test.go)
fails any job whose checkout lacks `persist-credentials: false`, and its
`persistedCheckouts` allowlist is empty. `release.sh` pushes the release tag
with a one-shot credential helper that answers only for `github.com`, from the
`GITHUB_TOKEN` of that one command's environment. The push names
`https://github.com/$GITHUB_REPOSITORY.git` rather than `origin`, runs no hook,
reads no system config, and is refused if any `url.*.insteadOf` or
`pushInsteadOf` would rewrite it.

The release job's steps are pinned in
[`release_privilege_test.go`](internal/archtest/release_privilege_test.go),
as are the root `package.json` scripts and the `release.sh` lines that run a
file or an npm tool. Changing one, including an action bump from Dependabot,
means updating the pin in the same PR.

The VS Code extension's `verdict-<version>.vsix` passes through three jobs.
`vsix` in [`release.yml`](.github/workflows/release.yml) installs the
extension's npm dependencies and packages it, with a read-only token and no
secret or OIDC identity. The release job takes that one file and GoReleaser
lists it in `checksums.txt`, so the signature and the provenance attestation over
that file cover it as they cover the archives. `extension-registries` then calls
[`publish-extension.yml`](.github/workflows/publish-extension.yml), which
verifies the signature and the `.vsix` digest before it installs the publishers.
To finish a failed publish, re-run all jobs: each stage skips what already
shipped. npm takes a version once, so for a platform package that npm lists but
does not serve yet, the second run uploads nothing: it waits for the same file
and then publishes the wrapper. Until then `latest` stays on the previous
release. Every run compares all seven packages with this build, also when npm
already has them. If npm never lists the version, never serves the file, or serves other
content, that version cannot be repaired: release a new patch version. A second
run of the release commit checks the signature and attests the provenance like
the first.

A signing certificate names the workflow file of the job that asked for it, so
any job of `release.yml` with `id-token: write` could sign a release that the
installers accept. A job with that permission can also ask for a token for any
audience, and npm's trusted publisher checks the filename of the calling
workflow, so moving a job into a called workflow does not protect the npm
packages. Only the `release` job holds the permission. The registry publishers
are third-party code, so their job holds none and publishes with registry tokens.
`publish-extension.yml` stays a separate file with its own `marketplace`
environment, so a grant added there by mistake still could not sign a release.

Registry setup lives outside the repository:

- Set `RELEASE_APP_CLIENT_ID` (variable) and `RELEASE_APP_PRIVATE_KEY` (secret)
  on the `release` environment. Install the App on this repository with
  Contents read/write and Pull requests read/write. The secret must contain the
  full PEM, including its BEGIN and END lines. Set both before merging: pending
  changesets already exist on `main`, so its first push runs version mode.
- Add `VSCE_PAT` (VS Code Marketplace) and `OVSX_PAT` (Open VSX) as secrets of
  the `marketplace` environment. A registry without its token is skipped with a
  notice.
- Name the `release` environment in the trusted publisher of each of the seven
  npm packages. This is defence in depth; the barrier is that no publishing job
  can ask for a token.

`checksums.txt` lists the six archives, their SBOMs, and the `.vsix`. It does
not list `install.sh`, `install.ps1`, or `commit.txt`.

Before merging the Version PR, write `release/highlights/<version>.md`: six to
eight `- **Title.** what it does for you` highlight bullets, then a
`### Breaking changes` list with one migration line per item. The body then
opens with `**v<version>** · N changes`, those highlights, and
`### Plus M more fixes and improvements.`, and folds the full section into a
`Full changelog` `<details>` block. Without the file the body is the section
alone and the render warns. It lives outside `.changeset/` because changesets
parses every `.changeset/*.md` as a changeset, and outside `docs/` because every
page there needs a line in `docs/README.md`.

The wrapper also carries the TypeScript client as its `./client` subpath
export, so one install brings both. `scripts/release.sh` checks the built
client before it tags (a published version cannot gain it later) and publishes
with `--require-client`, which refuses a wrapper without it.

Artifact names are frozen in [`release/contract.json`](release/contract.json).
`.goreleaser.yml`, the npm scripts, the formula generator, and the archive
allowlist both installers carry must match it; the contract tests fail
otherwise. `verdict --version` prints the tag in release binaries (ldflags
`main.version`) and the `package.json` version for source builds.

To verify a release by hand, download `checksums.txt`,
`checksums.txt.sigstore.json`, and `commit.txt` from the GitHub Release, then:

```bash
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/stainless-code/verdict/\.github/workflows/release\.yml@refs/heads/main$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-github-workflow-trigger push \
  --certificate-github-workflow-sha "$(cat commit.txt)" \
  checksums.txt
```

The certificate identity is the `main` push that signed the release, not the
tag: the Release workflow triggers on `on: push: branches: [main]`, so GitHub
mints `.../release.yml@refs/heads/main`. The certificate's workflow-SHA claim
is the commit the tag points at, and `commit.txt` publishes that commit so
verification pins to this build instead of any run of the same workflow. The
trigger pin (`--certificate-github-workflow-trigger push`) rules out a
`workflow_dispatch` run at that same commit, which would otherwise mint the
same identity and the same SHA claim.

Then compare the SHA-256 of the archive or `.vsix` with its line in
`checksums.txt`.

The release job runs this same verification against the assets it published
(`Verify the published checksums signature` in
[`.github/workflows/release.yml`](.github/workflows/release.yml)), with the
identity and issuer as literals: a release nobody can verify this way fails the
run instead of shipping.

Dry-run (publishes nothing, pushes nothing, needs no secrets):
`make release-dry-run`. It builds snapshot archives, the client (the `client`
job's own stage) and the npm tree (a fake `npm` records argv), checks that a
placeholder `.vsix` reaches `checksums.txt`,
renders the formula and grades it with `brew style` and
`brew audit --strict` in a throwaway local tap (`make formula-audit`), checks
the `npm pack` contents, and runs the contract tests. CI runs it on every PR.
The real chain (`scripts/release.sh`) runs only from the Release workflow
after a Version PR merges, and audits the formula again before the tap push.
A later push without a changeset runs it too. If the version is out already, from
an earlier commit, with every file on GitHub and every package on npm, it says so
and ends with 0. Otherwise it refuses, because the tag is not on that commit.
The tap push stays off until tap auth lands (`TAP_PUSH=1` with
`TAP_GITHUB_TOKEN`).

`make deadcode` ratchets against unreachable functions
(`deadcode -test ./...`). Entries the tool cannot resolve, such as the
`pkg/verdict` SDK that other repositories dial, live in
[`scripts/deadcode-baseline.txt`](scripts/deadcode-baseline.txt). It runs in
`make ci-go`.

## Formatting

Markdown is normalized with one-shot `bun fmt` runs and human review. Tables
and JSON blocks stay tidy, and prompt examples are never reflowed. We commit
no formatter config (Bun is already the house runtime) and leave prose line
length unmanaged. Run `bun fmt --check .` before pushing, and fix only what it
flags outside `skills/verdict/prompts/` examples. `install-skill.sh` wires `hooks/pre-commit`
(formatting plus `shellcheck -S warning` over staged shell files; check-only,
never rewrites), so the gates run on every commit.

## Commit style

One focused commit per change: `<area>: <imperative summary>` (≤72
chars), blank line, 1–3 lines saying what changed and why. Areas
match the tree (`core`, `mcp`, `pkg`, `client`, `skill`, `upgrade`,
`action`, `ci`, `docs`, `evals`). No trailers, no merge commits on
feature branches, never touch `main` directly, and never a CI-skip directive
in the message ([`docs/ci-and-tests.md`](docs/ci-and-tests.md)).

## Issues and pull requests

Use the issue templates (bug reports name the verb and paste the
`--json` envelope; features name the surface they touch) and fill in
the PR template checklist. A language pack, an offline eval fixture, and a host
adapter each have their own template — `language_pack.yml` and
`eval_fixture.yml` — and their own guide:
[`docs/contributing-packs.md`](docs/contributing-packs.md) has the copy-pasteable
layout, the eval-case contract, and the verification checklist for each.

Verbs are: `demo`, `fetch`, `post`, `triage`,
`report`, `next`, `show`, `verify`, `doctor`, `calibrate`,
`fetch-local`, `run`, `loop`, `record`, `panel`, `adopt`, `ingest`, `fix`, `handoff`, `check-tree`, `ready`, `pr-wait`,
`trend`, `risk`, `index`, `journal`, `backtest`, `learn`, `pack`, `extension`, `init`, `threads`, `skill`, `upgrade`, `uninstall`,
`serve`, `dashboard`, `lsp`
— plus the hidden `mcp` stdio transport. If your change adds or
renames one, the templates, the manual, and `cmd/verdict/usage.go`
must agree; [`docs/adding-a-verb.md`](docs/adding-a-verb.md) is the
step-by-step list of every file a new verb touches.

Security bugs follow `SECURITY.md`, never the public templates.

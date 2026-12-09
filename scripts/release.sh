#!/bin/bash
#
#
#
#
#
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

VERSION="$(node -p "require('./package.json').version")"
if [ -z "$VERSION" ]; then
  echo "release: package.json has no version" >&2
  exit 1
fi
TAG_PREFIX="$(node -p "require('./release/contract.json').tagPrefix")"
REPO="$(node -p "require('./release/contract.json').repo")"
COMMIT_FILE="$(node -p "require('./release/contract.json').commit")"
TAP_REPO="$(node -p "require('./release/contract.json').formula.tap")"
TAP_GH_REPO="${TAP_REPO%%/*}/homebrew-${TAP_REPO#*/}"
TAP_FORMULA="$(node -p "require('./release/contract.json').formula.path")"
TAG="${TAG_PREFIX}${VERSION}"
VSIX="$(node -p "require('./release/contract.json').vsix.replaceAll('{version}', require('./package.json').version)")"

TAP_DIR=""
NOTES_FILE=""
STAGE_DIR=""
cleanup() {
  if [ -n "$TAP_DIR" ]; then rm -rf "$TAP_DIR"; fi
  if [ -n "$NOTES_FILE" ]; then rm -f "$NOTES_FILE"; fi
  if [ -n "$STAGE_DIR" ]; then rm -rf "$STAGE_DIR"; fi
}
trap cleanup EXIT

die() {
  echo "release: $*" >&2
  exit 1
}

# client_files prints the files the client's sources compile to, under $1.
client_files() {
  local src name
  for src in clients/ts/src/*.ts; do
    name="${src##*/}"
    printf '%s\n' "$1/${name%.ts}.d.ts" "$1/${name%.ts}.js"
  done
}

# require_client proves VERDICT_CLIENT_DIR holds the built TS client and
# nothing else. The job that built it ran third-party code, and npm publishes
# what is there. Call it before a step that cannot be undone.
require_client() {
  local dir="${VERDICT_CLIENT_DIR:-}" want found file
  [ -n "$dir" ] || die "VERDICT_CLIENT_DIR is not set; the release needs the TS client the client job built"
  want="$(client_files "$dir" | LC_ALL=C sort)"
  found="$(find "$dir" -mindepth 1 2>/dev/null | LC_ALL=C sort || true)"
  [ "$found" = "$want" ] ||
    die "VERDICT_CLIENT_DIR ($dir) must hold exactly the .js and .d.ts file of each clients/ts/src source"
  while IFS= read -r file; do
    if [ ! -f "$file" ] || [ -L "$file" ]; then die "$file is not a regular file"; fi
  done <<<"$want"
}

# remote_tag_commit prints the commit origin's $TAG names, or nothing.
remote_tag_commit() {
  local sha
  sha="$(git ls-remote --tags origin "refs/tags/$TAG^{}" | awk 'NR == 1 { print $1 }')"
  if [ -z "$sha" ]; then
    sha="$(git ls-remote --tags origin "refs/tags/$TAG" | awk 'NR == 1 { print $1 }')"
  fi
  printf '%s' "$sha"
}

# push_tag pushes $TAG to the repository the workflow runs for, by URL: the
# release job's earlier steps run third-party code in this checkout, and
# origin's push URL is theirs to rewrite. So is the config, and a
# url.*.insteadOf or pushInsteadOf entry rewrites even an explicit URL: any is
# refused. actions/checkout writes none to the repository with
# persist-credentials: false (at the SHA release.yml pins,
# src/git-auth-helper.ts configureGlobalAuth puts its insteadOf in a temporary
# HOME it removes, and configureSubmoduleAuth writes one only under
# persistCredentials). The push runs no hook and reads no system config.
# The release job's checkout persists no credential, so with GITHUB_TOKEN set
# the push carries a one-shot helper that answers git's `get` for github.com
# alone, from the environment. The config rides two more GIT_CONFIG_* entries
# on this one command, after any already set: the token is in no argv, URL or
# file, and the helper text holds the variable's name, never its value. The
# empty first helper clears any inherited one; git appends the operation, which
# the helper's `sh -c` reads as $1. Without GITHUB_TOKEN, git uses
# the credentials it has.
push_tag() {
  [ -n "${GITHUB_REPOSITORY:-}" ] || die "GITHUB_REPOSITORY is not set; the tag push names the repository it pushes to"
  [ "$GITHUB_REPOSITORY" = "$REPO" ] ||
    die "GITHUB_REPOSITORY is $GITHUB_REPOSITORY, but release/contract.json names $REPO; refusing to push $TAG there"
  local url="https://github.com/$GITHUB_REPOSITORY.git" rewrites
  rewrites="$(GIT_CONFIG_NOSYSTEM=1 git config --get-regexp '^url\..*\.(insteadof|pushinsteadof)$' || true)"
  [ -z "$rewrites" ] ||
    die "git config rewrites URLs, which would send the tag push and its credential elsewhere; refusing: $rewrites"
  if [ -z "${GITHUB_TOKEN:-}" ]; then
    GIT_CONFIG_NOSYSTEM=1 git -c core.hooksPath=/dev/null push "$url" "refs/tags/$TAG"
    return
  fi
  local n="${GIT_CONFIG_COUNT:-0}"
  env GIT_TERMINAL_PROMPT=0 GIT_CONFIG_NOSYSTEM=1 \
    "GIT_CONFIG_COUNT=$((n + 2))" \
    "GIT_CONFIG_KEY_$n=credential.helper" "GIT_CONFIG_VALUE_$n=" \
    "GIT_CONFIG_KEY_$((n + 1))=credential.helper" \
    "GIT_CONFIG_VALUE_$((n + 1))=!sh -c 'grep -xF host=github.com >/dev/null && test \"\$1\" = get && echo username=x-access-token && echo \"password=\$GITHUB_TOKEN\"' token-helper" \
    git -c core.hooksPath=/dev/null push "$url" "refs/tags/$TAG"
}

stage_tag() {
  # The tag is the point of no return: render the release body first, so a
  # body GitHub would refuse (scripts/release-notes.mjs checks the
  # size limit) stops the run before a tag exists that no release can follow.
  prepare_notes
  [ -x node_modules/.bin/changeset ] ||
    die "node_modules/.bin/changeset missing: run bun install (the release tags through changesets)"
  node_modules/.bin/changeset git-tag
  local head local_commit remote_commit
  head="$(git rev-parse HEAD)"
  if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
    local_commit="$(git rev-parse "refs/tags/$TAG^{commit}")"
  else
    local_commit=""
  fi
  remote_commit="$(remote_tag_commit)"
  if [ -n "$remote_commit" ]; then
    if [ -z "$local_commit" ]; then
      git fetch --force origin "refs/tags/$TAG:refs/tags/$TAG"
      local_commit="$(git rev-parse "refs/tags/$TAG^{commit}")"
    fi
    [ "$local_commit" = "$remote_commit" ] ||
      die "tag $TAG is $remote_commit on origin but $local_commit locally; refusing to move it"
    [ "$remote_commit" = "$head" ] ||
      die "tag $TAG points at $remote_commit, not HEAD $head"
    echo "release: tag $TAG already on origin at $remote_commit; skipping push"
    return 0
  fi
  [ -n "$local_commit" ] || die "changeset git-tag did not create $TAG"
  [ "$local_commit" = "$head" ] ||
    die "tag $TAG points at $local_commit, not HEAD $head"
  # A pushed tag cannot be taken back; its release carries the .vsix and its
  # npm wrapper the client.
  require_vsix
  require_client
  push_tag
}

# require_vsix hands GoReleaser the file the vsix job packaged, to list in
# checksums.txt and upload. That job ran third-party code, so anything but the
# one regular file is refused. Call it before a step that cannot be undone.
require_vsix() {
  local dir="${VERDICT_VSIX_DIR:-}" found
  [ -n "$dir" ] || die "VERDICT_VSIX_DIR is not set; the release needs the $VSIX the vsix job packaged"
  found="$(find "$dir" -mindepth 1 2>/dev/null || true)"
  if [ "$found" != "$dir/$VSIX" ] || [ ! -f "$dir/$VSIX" ] || [ -L "$dir/$VSIX" ]; then
    die "VERDICT_VSIX_DIR ($dir) must hold exactly one regular file, $VSIX"
  fi
  export VERDICT_VSIX="$dir/$VSIX"
}

archive_files() {
  node - <<'EOF'
const c = require("./release/contract.json");
const v = require("./package.json").version;
for (const entry of c.archives) console.log(entry.file.replaceAll("{version}", v));
EOF
}

expected_assets() {
  node - <<'EOF'
const c = require("./release/contract.json");
const v = require("./package.json").version;
for (const entry of c.archives) {
  const file = entry.file.replaceAll("{version}", v);
  console.log(file);
  console.log(file + c.sbomSuffix);
}
console.log(c.checksums);
console.log(c.signatureBundle);
console.log(c.commit);
console.log("install.sh");
console.log("install.ps1");
console.log(c.vsix.replaceAll("{version}", v));
EOF
}

RELEASE_ASSETS=""
release_assets() {
  local out
  if out="$(gh api "repos/$REPO/releases/tags/$TAG" --jq '.assets[].name' 2>&1)"; then
    RELEASE_ASSETS="$out"
    return 0
  fi
  case "$out" in
    *"HTTP 404"* | *"Not Found"*) return 1 ;;
  esac
  die "gh api release $TAG failed: $out"
}

# has_asset <name> <newline-delimited list> reports whole-line membership in
# bash alone. A pipeline into `grep -q` cannot: grep exits at the first match,
# the producer takes SIGPIPE, and pipefail fails a present asset (STA-378).
has_asset() {
  case $'\n'"$2"$'\n' in
    *$'\n'"$1"$'\n'*) return 0 ;;
  esac
  return 1
}

RELEASE_STATE=""
RELEASE_MISSING=""
detect_release() {
  local name missing=""
  RELEASE_MISSING=""
  if ! release_assets; then
    RELEASE_STATE=absent
    return 0
  fi
  while IFS= read -r name; do
    [ -n "$name" ] || continue
    if ! has_asset "$name" "$RELEASE_ASSETS"; then
      missing="$missing $name"
    fi
  done < <(expected_assets)
  if [ -n "$missing" ]; then
    RELEASE_STATE=partial
    RELEASE_MISSING="$missing"
  else
    RELEASE_STATE=complete
  fi
}

stage_goreleaser() {
  goreleaser check
  detect_release
  case "$RELEASE_STATE" in
    complete)
      echo "release: GitHub Release $TAG already has every contract asset; skipping GoReleaser"
      return 0
      ;;
    partial)
      if [ "$RELEASE_MISSING" = " $COMMIT_FILE" ]; then
        echo "release: GitHub Release $TAG is missing only $COMMIT_FILE; pinning it without a rebuild"
        stage_release_commit
      else
        require_vsix
        echo "release: GitHub Release $TAG is missing:$RELEASE_MISSING; deleting the incomplete release and rebuilding"
        gh release delete "$TAG" --repo "$REPO" --yes
        build_release
      fi
      ;;
    absent) build_release ;;
  esac
  detect_release
  [ "$RELEASE_STATE" = complete ] \
    || die "GitHub Release $TAG is still missing:$RELEASE_MISSING after publishing $COMMIT_FILE"
}

build_release() {
  require_vsix
  prepare_notes
  goreleaser release --clean --release-notes "$NOTES_FILE"
  stage_release_commit
}

# prepare_notes renders the release body into a file outside dist/
# (GoReleaser's --clean empties dist): CHANGELOG.md's section for this version,
# led by the hand-written release/highlights/<version>.md when that file exists
# (scripts/release-notes.mjs composes both).
prepare_notes() {
  if [ -z "$NOTES_FILE" ]; then NOTES_FILE="$(mktemp)"; fi
  node scripts/release-notes.mjs "$VERSION" > "$NOTES_FILE"
  [ -s "$NOTES_FILE" ] || die "scripts/release-notes.mjs produced no notes for $VERSION"
}

# live_body prints the published release body. A missing release dies here: a
# body stage with nothing to attach a changelog to is a broken run, not a
# no-op.
live_body() {
  local out
  if out="$(gh api "repos/$REPO/releases/tags/$TAG" --jq '.body // ""' 2>&1)"; then
    printf '%s' "$out"
    return 0
  fi
  case "$out" in
    *"HTTP 404"* | *"Not Found"*)
      die "GitHub Release $TAG does not exist; publish the assets before the body"
      ;;
  esac
  die "gh api release $TAG failed: $out"
}

# stage_release_body makes the published body the rendered notes and proves
# it by reading the release back. GoReleaser publishes the assets, but its body
# path is not dependable: release 0.5.0 went out with a one-byte body while the
# notes file held 15.9 kB and every step reported success, so the publisher
# asserts the artifact it can read instead of trusting the pipe that feeds it.
# An equal body is left untouched, which makes a re-run idempotent.
stage_release_body() {
  local live want
  detect_release
  [ "$RELEASE_STATE" = complete ] \
    || die "GitHub Release $TAG is not complete${RELEASE_MISSING:+ (missing:$RELEASE_MISSING)}; a body on an incomplete release would make a broken run look shipped"
  prepare_notes
  live="$(live_body)"
  want="$(<"$NOTES_FILE")"
  if same_body "$live" "$want"; then
    if [ "$live" = "$want" ]; then
      echo "release: GitHub Release $TAG already carries the $VERSION release notes"
    else
      echo "release: GitHub Release $TAG already carries the $VERSION release notes (whitespace normalised by GitHub)"
    fi
    return 0
  fi
  echo "release: GitHub Release $TAG body does not match the rendered $VERSION release notes ($(printf '%s' "$live" | wc -c | tr -d '[:space:]') bytes published, $(wc -c <"$NOTES_FILE" | tr -d '[:space:]') expected); rewriting it"
  gh release edit "$TAG" --repo "$REPO" --notes-file "$NOTES_FILE"
  live="$(live_body)"
  same_body "$live" "$want" \
    || die "GitHub Release $TAG body still does not match the rendered $VERSION release notes after gh release edit"
  echo "release: GitHub Release $TAG body set to the rendered $VERSION release notes"
}

# same_body reports whether the published body carries the rendered notes'
# text. GitHub may hand a body back with CRLF line endings or trailing blanks
# it did not store, so the comparison ignores exactly that and nothing else: a
# correct release must never fail because of whitespace, and a wrong one must
# never pass because of it.
same_body() { # $1 = published body, $2 = rendered notes
  [ "$(normalized_body "$1")" = "$(normalized_body "$2")" ]
}

normalized_body() {
  printf '%s' "$1" | tr -d '\r' | sed -e 's/[[:blank:]]*$//'
}

release_commit() {
  local sha
  if ! sha="$(git rev-parse -q --verify "refs/tags/$TAG^{commit}")"; then
    git fetch --force --quiet origin "refs/tags/$TAG:refs/tags/$TAG" \
      || die "cannot resolve tag $TAG"
    sha="$(git rev-parse -q --verify "refs/tags/$TAG^{commit}")" \
      || die "cannot resolve tag $TAG"
  fi
  printf '%s\n' "$sha"
}

stage_release_commit() {
  local sha
  sha="$(release_commit)"
  [ -n "$STAGE_DIR" ] || STAGE_DIR="$(mktemp -d)"
  printf '%s\n' "$sha" > "$STAGE_DIR/$COMMIT_FILE"
  gh release upload "$TAG" "$STAGE_DIR/$COMMIT_FILE" --repo "$REPO" --clobber
  echo "release: published $COMMIT_FILE ($sha) on $TAG"
}

npm_packages() {
  node - <<'EOF'
const c = require("./release/contract.json");
for (const entry of c.archives) console.log(entry.npmPackage);
console.log(c.npm.wrapper);
EOF
}

npm_published() {
  [ "$(npm view "$1@$VERSION" version 2>/dev/null || true)" = "$VERSION" ]
}

ensure_release_archives() {
  local name
  for name in $(archive_files); do
    if [ ! -f "dist/$name" ]; then
      echo "release: dist/ is missing $name; downloading the $TAG release assets"
      mkdir -p dist
      gh release download "$TAG" --repo "$REPO" --dir dist --clobber
      return 0
    fi
  done
}

stage_npm() {
  local missing="" pkg
  for pkg in $(npm_packages); do
    npm_published "$pkg" || missing="$missing $pkg"
  done
  if [ -z "$missing" ]; then
    echo "release: npm already has every $VERSION package; skipping publish"
    return 0
  fi
  echo "release: npm is missing:$missing"
  ensure_release_archives
  require_client
  node scripts/publish-npm.mjs --skip-existing --require-client --client-dist="$VERDICT_CLIENT_DIR"
}

ensure_checksums() {
  local checksums
  checksums="$(node -p "require('./release/contract.json').checksums")"
  if [ ! -f "dist/$checksums" ]; then
    mkdir -p dist
    gh release download "$TAG" --repo "$REPO" --dir dist --pattern "$checksums" --clobber
  fi
}

stage_tap() {
  if [ "${TAP_PUSH:-0}" != "1" ]; then
    echo "release: tap push skipped (TAP_PUSH!=1); render the formula with make release-dry-run"
    return 0
  fi
  if [ -z "${TAP_GITHUB_TOKEN:-}" ]; then
    die "TAP_PUSH=1 needs TAP_GITHUB_TOKEN"
  fi
  ensure_checksums
  if [ ! -f dist/verdict.rb ]; then
    node scripts/generate-formula.mjs --version "$VERSION" --dist dist --out dist/verdict.rb
  fi
  sh scripts/brew-audit.sh dist/verdict.rb
  TAP_DIR="$(mktemp -d)"
  git clone --quiet "https://x-access-token:${TAP_GITHUB_TOKEN}@github.com/${TAP_GH_REPO}.git" "$TAP_DIR"
  if [ -f "$TAP_DIR/$TAP_FORMULA" ] && cmp -s dist/verdict.rb "$TAP_DIR/$TAP_FORMULA"; then
    echo "release: tap already carries the $VERSION formula; skipping push"
    return 0
  fi
  mkdir -p "$TAP_DIR/$(dirname "$TAP_FORMULA")"
  cp dist/verdict.rb "$TAP_DIR/$TAP_FORMULA"
  git -C "$TAP_DIR" add "$TAP_FORMULA"
  git -C "$TAP_DIR" -c user.name="verdict-release" \
    -c user.email="verdict-release@users.noreply.github.com" \
    commit -m "verdict ${VERSION}"
  attempt=1
  until git -C "$TAP_DIR" push origin HEAD:main; do
    if [ "$attempt" -ge 3 ]; then
      die "tap push to ${TAP_GH_REPO} still rejected after ${attempt} attempts"
    fi
    attempt=$((attempt + 1))
    git -C "$TAP_DIR" pull --rebase --quiet origin main
  done
}

# stage_client compiles the TS client the npm wrapper carries. The compiler is
# third-party code, so its own job runs this with a read-only token and the
# release job takes only the result (require_client). Not part of run_all.
stage_client() {
  [ -n "${VERDICT_CLIENT_DIR:-}" ] || die "VERDICT_CLIENT_DIR is not set; it names where the client goes"
  node clients/ts/scripts/gen-ts-types.mjs --check
  without_secrets bun install --cwd clients/ts --frozen-lockfile --ignore-scripts
  without_secrets clients/ts/node_modules/.bin/tsc -p clients/ts/tsconfig.json --outDir "$VERDICT_CLIENT_DIR"
  # Graded here too, so a source layout the release would refuse fails first.
  require_client
}

# The editor extension passes through three jobs, and neither stage below is
# part of run_all. `vsix` installs the extension's npm dependencies, so its job
# holds a read-only token and nothing else. The release job lists the file it
# made in the signed checksums.txt (require_vsix). `registries` publishes that
# signed file from publish-extension.yml: it cannot write the release or ask
# for an OIDC token.
stage_vsix() {
  local remote
  # This runs before the tag exists, so an untagged version is packaged too.
  remote="$(remote_tag_commit)"
  if [ -n "$remote" ] && [ "$remote" != "$(git rev-parse HEAD)" ]; then
    echo "release: $TAG was released from another commit; no $VSIX to package"
    return 0
  fi
  [ -n "${VERDICT_VSIX_DIR:-}" ] || die "VERDICT_VSIX_DIR is not set; it names where $VSIX goes"
  mkdir -p "$VERDICT_VSIX_DIR"
  without_secrets bun install --cwd clients/vscode --frozen-lockfile
  without_secrets node clients/vscode/scripts/package.mjs "$VERDICT_VSIX_DIR"
  [ -f "$VERDICT_VSIX_DIR/$VSIX" ] || die "packaging produced no $VSIX"
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    echo "path=$VERDICT_VSIX_DIR/$VSIX" >>"$GITHUB_OUTPUT"
  fi
}

# verify_vsix proves the .vsix in $1 is the one this commit's release signed.
# It pins the commit checked out here, not the release's own commit.txt.
verify_vsix() {
  local checksums bundle identity issuer trigger want got
  checksums="$(node -p "require('./release/contract.json').checksums")"
  bundle="$(node -p "require('./release/contract.json').signatureBundle")"
  identity="$(node -p "require('./release/contract.json').cosign.identity")"
  issuer="$(node -p "require('./release/contract.json').cosign.issuer")"
  trigger="$(node -p "require('./release/contract.json').cosign.trigger")"
  gh release download "$TAG" --repo "$REPO" --dir "$1" \
    --pattern "$VSIX" --pattern "$checksums" --pattern "$bundle" --clobber
  without_secrets cosign verify-blob \
    --bundle "$1/$bundle" \
    --certificate-identity "$identity" \
    --certificate-oidc-issuer "$issuer" \
    --certificate-github-workflow-trigger "$trigger" \
    --certificate-github-workflow-sha "$(git rev-parse HEAD)" \
    "$1/$checksums" || die "$checksums on $TAG failed signature verification; publishing nothing"
  want="$(awk -v f="$VSIX" '$2 == f { print $1 }' "$1/$checksums")"
  got="$(node -p 'require("node:crypto").createHash("sha256").update(require("node:fs").readFileSync(process.argv[1])).digest("hex")' "$1/$VSIX")"
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    die "$VSIX on $TAG does not match the signed $checksums; publishing nothing"
  fi
  echo "release: $VSIX matches the signed $checksums"
}

# stage_registries publishes the .vsix the release carries to each registry that
# has a token: VSCE_PAT for the VS Code Marketplace, OVSX_PAT for Open VSX.
stage_registries() {
  local failed=""
  # A Version-PR run reaches this job with a version nobody released.
  if [ "$(remote_tag_commit)" != "$(git rev-parse HEAD)" ]; then
    echo "release: $TAG is not the checked-out commit; no extension to publish"
    return 0
  fi
  release_assets || die "GitHub Release $TAG does not exist; publish it before the extension"
  has_asset "$VSIX" "$RELEASE_ASSETS" || die "GitHub Release $TAG has no $VSIX; re-run the release job first"
  [ -n "${VSCE_PAT:-}" ] || echo "::notice::VSCE_PAT is not set; $VSIX was not published to the VS Code Marketplace"
  [ -n "${OVSX_PAT:-}" ] || echo "::notice::OVSX_PAT is not set; $VSIX was not published to Open VSX"
  if [ -z "${VSCE_PAT:-}" ] && [ -z "${OVSX_PAT:-}" ]; then return 0; fi
  [ -n "$STAGE_DIR" ] || STAGE_DIR="$(mktemp -d)"
  # Verified before the publishers are installed, while no third-party code is here.
  verify_vsix "$STAGE_DIR"
  without_secrets bun install --cwd clients/vscode --frozen-lockfile
  if [ -n "${VSCE_PAT:-}" ]; then
    without_oidc env -u OVSX_PAT -u GH_TOKEN -u GITHUB_TOKEN \
      clients/vscode/node_modules/.bin/vsce publish --packagePath "$STAGE_DIR/$VSIX" --skip-duplicate ||
      failed="$failed marketplace"
  fi
  if [ -n "${OVSX_PAT:-}" ]; then
    without_oidc env -u VSCE_PAT -u GH_TOKEN -u GITHUB_TOKEN \
      clients/vscode/node_modules/.bin/ovsx publish --packagePath "$STAGE_DIR/$VSIX" --skip-duplicate ||
      failed="$failed open-vsx"
  fi
  [ -z "$failed" ] || die "publishing $VSIX failed on:$failed"
}

# without_oidc hides a job's identity from a step that must not use it.
without_oidc() {
  env -u ACTIONS_ID_TOKEN_REQUEST_URL -u ACTIONS_ID_TOKEN_REQUEST_TOKEN "$@"
}

# without_secrets runs a build step that needs none of the release's credentials.
without_secrets() {
  without_oidc env -u VSCE_PAT -u OVSX_PAT -u GH_TOKEN -u GITHUB_TOKEN -u TAP_GITHUB_TOKEN "$@"
}

run_all() {
  goreleaser check
  require_client
  stage_tag
  stage_goreleaser
  stage_release_body
  stage_npm
  stage_tap
}

case "${1:-all}" in
  all) run_all ;;
  tag | goreleaser | npm | tap | client | vsix | registries) "stage_$1" ;;
  body) stage_release_body ;;
  *) die "unknown stage '$1' (want: tag, goreleaser, body, npm, tap, client, vsix, registries, or no argument)" ;;
esac

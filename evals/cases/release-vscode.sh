#!/usr/bin/env bash
#
# The release's editor-extension path: the .vsix packaged without any
# credential, taken by the release only as the single file it should be and
# before anything that cannot be undone, published to a registry only after it
# matches the signed checksums, and no credential on a command line or in a
# step that does not need it.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# A copy root holds only what the stages read; every tool they would launch is a
# stub that logs its argv and which tokens it was handed.
COPY="$EVAL_SANDBOX/vscode-release"
LOG="$COPY/calls.log"
mkdir -p "$COPY/scripts" "$COPY/release" "$COPY/bin" "$COPY/node_modules/.bin" \
  "$COPY/published" "$COPY/clients/vscode/scripts" "$COPY/clients/vscode/node_modules/.bin"
cp "$EVAL_ROOT/scripts/release.sh" "$EVAL_ROOT/scripts/release-notes.mjs" "$COPY/scripts/"
cp "$EVAL_ROOT/release/contract.json" "$COPY/release/"
printf '{"version": "9.9.9"}\n' >"$COPY/package.json"
printf '# changelog\n\n## 9.9.9\n\n- Alpha.\n' >"$COPY/CHANGELOG.md"
VSIX="verdict-9.9.9.vsix"
HEAD_SHA=1111111111111111111111111111111111111111

stub() { # $1 = path, $2 = name in the log, $3 = extra shell
  {
    printf '#!/usr/bin/env bash\n'
    printf 'echo "%s $* [${VSCE_PAT:+vsce}${OVSX_PAT:+ovsx}${GH_TOKEN:+gh}${ACTIONS_ID_TOKEN_REQUEST_TOKEN:+oidc}]" >>"%s"\n' "$2" "$LOG"
    printf '%s\n' "${3:-}"
  } >"$1"
  chmod +x "$1"
}

stub "$COPY/bin/git" git "case \"\$*\" in
  'rev-parse HEAD' | 'rev-parse '*refs/tags/*) echo $HEAD_SHA ;;
  ls-remote*) cat '$COPY/tagged' ;;
esac"
stub "$COPY/bin/gh" gh "case \"\$1 \$2\" in
  'api repos/'*)
    if [ -f '$COPY/absent' ]; then echo 'gh: Not Found (HTTP 404)' >&2; exit 1; fi
    cat '$COPY/assets' ;;
  'release upload') ;;
  'release delete') ;;
  'release download')
    while [ \$# -gt 0 ]; do
      if [ \"\$1\" = --dir ]; then cp '$COPY/published/'* \"\$2/\"; fi
      shift
    done ;;
  *) exit 64 ;;
esac"
# A published release carries every asset in $COPY/full-assets.
stub "$COPY/bin/goreleaser" goreleaser "if [ \"\$1\" = release ]; then
  echo \"goreleaser-vsix \${VERDICT_VSIX:-unset}\" >>'$LOG'
  rm -f '$COPY/absent'
  cp '$COPY/full-assets' '$COPY/assets'
fi"
stub "$COPY/bin/cosign" cosign "[ ! -f '$COPY/cosign-rejects' ]"
stub "$COPY/bin/bun" bun
stub "$COPY/node_modules/.bin/changeset" changeset
stub "$COPY/clients/vscode/node_modules/.bin/vsce" vsce "[ ! -f '$COPY/vsce-down' ]"
stub "$COPY/clients/vscode/node_modules/.bin/ovsx" ovsx
cat >"$COPY/clients/vscode/scripts/package.mjs" <<STUB
import { appendFileSync, writeFileSync } from "node:fs";
const held = ["VSCE_PAT", "OVSX_PAT", "GH_TOKEN", "ACTIONS_ID_TOKEN_REQUEST_TOKEN"].filter((n) => process.env[n]);
appendFileSync("$LOG", \`package [\${held.join("")}]\n\`);
writeFileSync(\`\${process.argv[2]}/$VSIX\`, "vsix");
STUB

# The asset set comes from the contract, not from release.sh; the .vsix is
# spelled out, being the name a reader downloads.
(cd "$COPY" && node - <<'EOF') >"$COPY/full-assets"
const c = require("./release/contract.json");
for (const entry of c.archives) {
  const file = entry.file.replaceAll("{version}", "9.9.9");
  console.log(file);
  console.log(file + c.sbomSuffix);
}
for (const name of [c.checksums, c.signatureBundle, c.commit, "install.sh", "install.ps1"]) console.log(name);
console.log("verdict-9.9.9.vsix");
EOF

# shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
run_stage() { # $1 = stage, $2... = extra environment
  local stage="$1"
  shift
  printf 'call log\n' >"$LOG"
  set +e
  env -u VSCE_PAT -u OVSX_PAT -u VERDICT_VSIX -u VERDICT_VSIX_DIR \
    -u GITHUB_OUTPUT PATH="$COPY/bin:$PATH" \
    GH_TOKEN=gh-secret ACTIONS_ID_TOKEN_REQUEST_TOKEN=id-secret "$@" \
    bash "$COPY/scripts/release.sh" "$stage" >"$EVAL_OUT" 2>"$EVAL_ERR"
  EVAL_STATUS=$?
  set -e
}

tagged_at() { printf '%s\trefs/tags/v9.9.9^{}\n' "$1" >"$COPY/tagged"; }
log_line() { grep -n -m1 -E -- "$1" "$LOG" | cut -d: -f1 || true; }
called_before() { # $1 = label, $2 = earlier call, $3 = later call
  local first second
  first="$(log_line "$2")"
  second="$(log_line "$3")"
  if [ -n "$first" ] && [ -n "$second" ] && [ "$first" -lt "$second" ]; then
    good "$1"
  else
    bad "$1: '$2' at line '${first:-none}', '$3' at line '${second:-none}'"
  fi
}

# Leg 1 — the version was released from another commit (a Version-PR run).
tagged_at 2222222222222222222222222222222222222222
: >"$COPY/assets"
for stage in vsix registries; do
  run_stage "$stage" VSCE_PAT=v-secret OVSX_PAT=o-secret VERDICT_VSIX_DIR="$COPY/none"
  assert_exit "$stage: a version released elsewhere is a no-op" 0
  assert_file_nogrep "$stage: nothing was built or published for it" "$LOG" '^(gh|bun|package|vsce|ovsx)' -E
done

# Leg 2 — the .vsix is packaged before the tag exists and again on a re-run of a
# tagged release, each time without any credential and without touching GitHub.
for state in untagged tagged; do
  if [ "$state" = untagged ]; then : >"$COPY/tagged"; else tagged_at "$HEAD_SHA"; fi
  rm -rf "$COPY/out"
  : >"$COPY/step-output"
  run_stage vsix VERDICT_VSIX_DIR="$COPY/out" GITHUB_OUTPUT="$COPY/step-output"
  assert_exit "$state: the vsix stage packages" 0
  assert_eq "$state: the step output names the one file" "path=$COPY/out/$VSIX" "$(cat "$COPY/step-output")"
  assert_file_grep "$state: the build step held no credential" "$LOG" '^package \[\]$' -E
  assert_file_grep "$state: the dependency install held no credential" "$LOG" \
    '^bun install --cwd clients/vscode --frozen-lockfile \[\]$' -E
  assert_file_nogrep "$state: the vsix stage writes and publishes nowhere" "$LOG" '^(gh|vsce|ovsx) ' -E
done

# Leg 3 — the release takes the packaged file only when its directory holds that
# one regular file, and hands GoReleaser its path.
: >"$COPY/tagged"
GOOD="$COPY/downloaded"
mkdir -p "$GOOD" "$COPY/empty" "$COPY/extra" "$COPY/linked" "$COPY/misnamed"
printf 'vsix' >"$GOOD/$VSIX"
printf 'vsix' >"$COPY/extra/$VSIX"
printf 'more' >"$COPY/extra/checksums.txt"
ln -s "$GOOD/$VSIX" "$COPY/linked/$VSIX"
printf 'vsix' >"$COPY/misnamed/verdict-0.0.0.vsix"
for dir in empty extra linked misnamed; do
  : >"$COPY/absent"
  run_stage goreleaser VERDICT_VSIX_DIR="$COPY/$dir"
  assert_exit "$dir: the release refuses the directory" 1
  assert_file_grep "$dir: the refusal names what it wants" "$EVAL_ERR" "exactly one regular file, $VSIX"
  assert_file_nogrep "$dir: nothing was built" "$LOG" '^goreleaser release' -E
done
: >"$COPY/absent"
run_stage goreleaser
assert_exit "no directory: the release refuses" 1
assert_file_nogrep "no directory: nothing was built" "$LOG" '^goreleaser release' -E

: >"$COPY/absent"
run_stage goreleaser VERDICT_VSIX_DIR="$GOOD"
assert_exit "the release builds with the packaged file" 0
assert_file_grep "GoReleaser is handed that file" "$LOG" "^goreleaser-vsix $GOOD/$VSIX$" -E

# Leg 4 — a release that lacks only the .vsix is incomplete: it is rebuilt, and
# never deleted before the replacement file is in hand.
grep -v "^$VSIX\$" "$COPY/full-assets" >"$COPY/assets"
run_stage goreleaser VERDICT_VSIX_DIR="$COPY/empty"
assert_exit "an incomplete release without the file refuses" 1
assert_file_nogrep "the release was not deleted" "$LOG" '^gh release delete' -E
run_stage goreleaser VERDICT_VSIX_DIR="$GOOD"
assert_exit "an incomplete release is rebuilt" 0
called_before "the incomplete release is deleted, then rebuilt" '^gh release delete v9\.9\.9 ' '^goreleaser release '

# Leg 5 — the tag cannot be taken back, so it is not pushed without the file.
# The built client it also needs is graded by release-client.
mkdir -p "$COPY/clients/ts/src" "$COPY/client"
: >"$COPY/clients/ts/src/index.ts"
: >"$COPY/client/index.js"
: >"$COPY/client/index.d.ts"
: >"$COPY/tagged"
run_stage tag VERDICT_VSIX_DIR="$COPY/empty"
assert_exit "the tag stage refuses without the file" 1
assert_file_nogrep "no tag was pushed" "$LOG" '^git( -c [^ ]+)* push' -E
run_stage tag VERDICT_VSIX_DIR="$GOOD" VERDICT_CLIENT_DIR="$COPY/client" \
  GITHUB_REPOSITORY=stainless-code/verdict
assert_exit "the tag stage pushes with the file" 0
assert_file_grep "the tag was pushed" "$LOG" \
  '^git -c core\.hooksPath=/dev/null push https://github\.com/stainless-code/verdict\.git refs/tags/v9\.9\.9 ' -E

# The release as published: the signed checksums list the .vsix.
tagged_at "$HEAD_SHA"
cp "$COPY/full-assets" "$COPY/assets"
printf 'vsix' >"$COPY/published/$VSIX"
SUM="$(node -p 'require("node:crypto").createHash("sha256").update("vsix").digest("hex")')"
list_vsix() { printf '%s  %s\n' "$1" "$2" >"$COPY/published/checksums.txt"; }
list_vsix "$SUM" "$VSIX"
printf '{}' >"$COPY/published/checksums.txt.sigstore.json"

# Leg 6 — no registry set up: say so and succeed.
run_stage registries
assert_exit "a release with no registry set up succeeds" 0
assert_file_nogrep "no registry was published to" "$LOG" '^(vsce|ovsx|bun) ' -E
assert_file_grep "the Marketplace skip is a notice" "$EVAL_OUT" '::notice::VSCE_PAT is not set'
assert_file_grep "the Open VSX skip is a notice" "$EVAL_OUT" '::notice::OVSX_PAT is not set'

# Leg 7 — both tokens: verify, then publish the attached bytes, each with its
# own token.
run_stage registries VSCE_PAT=v-secret OVSX_PAT=o-secret
assert_exit "registry tokens publish" 0
assert_file_grep "the .vsix, checksums and bundle are downloaded" "$LOG" \
  "^gh release download v9\.9\.9 .* --pattern $VSIX --pattern checksums\.txt --pattern checksums\.txt\.sigstore\.json " -E
assert_file_grep "the signature is pinned to this workflow, push and commit" "$LOG" \
  "^cosign verify-blob --bundle .*/checksums\.txt\.sigstore\.json --certificate-identity https://github\.com/stainless-code/verdict/\.github/workflows/release\.yml@refs/heads/main --certificate-oidc-issuer https://token\.actions\.githubusercontent\.com --certificate-github-workflow-trigger push --certificate-github-workflow-sha $HEAD_SHA .*/checksums\.txt \[\]$" -E
called_before "it is verified before the publishers are installed" '^cosign verify-blob ' '^bun install '
called_before "and before anything is published" '^cosign verify-blob ' '^(vsce|ovsx) '
assert_file_nogrep "it is neither rebuilt nor re-uploaded" "$LOG" '^(package|gh release upload)' -E
assert_file_grep "the Marketplace gets only its token" "$LOG" "^vsce publish --packagePath .*/$VSIX --skip-duplicate \[vsce\]$" -E
assert_file_grep "Open VSX gets only its token" "$LOG" "^ovsx publish --packagePath .*/$VSIX --skip-duplicate \[ovsx\]$" -E
assert_file_grep "the dependency install held no credential" "$LOG" '^bun install .*\[\]$' -E
assert_file_nogrep "no token is on a command line" "$LOG" 'secret'

# Leg 8 — one token: only its registry is published to, even where the job
# could ask for an identity.
run_stage registries OVSX_PAT=o-secret
assert_exit "one token publishes" 0
assert_file_nogrep "the Marketplace is not attempted without its token" "$LOG" '^vsce ' -E
assert_file_grep "the Marketplace skip is still a notice" "$EVAL_OUT" '::notice::VSCE_PAT is not set'
assert_file_grep "Open VSX is published to" "$LOG" "^ovsx publish .* \[ovsx\]$" -E

# Leg 9 — anything short of a signed match publishes nothing.
refuses() { # $1 = label, $2 = refusal text
  run_stage registries VSCE_PAT=v-secret OVSX_PAT=o-secret
  assert_exit "$1: the stage fails" 1
  assert_file_grep "$1: the refusal says why" "$EVAL_ERR" "$2"
  assert_file_nogrep "$1: nothing was installed or published" "$LOG" '^(bun|vsce|ovsx) ' -E
}
: >"$COPY/cosign-rejects"
refuses "a bad signature" 'failed signature verification'
rm "$COPY/cosign-rejects"
printf 'tampered' >"$COPY/published/$VSIX"
refuses "a replaced .vsix" 'does not match the signed checksums.txt'
printf 'vsix' >"$COPY/published/$VSIX"
list_vsix "$SUM" "verdict-0.0.0.vsix"
refuses "an unlisted .vsix" 'does not match the signed checksums.txt'
list_vsix "$SUM" "$VSIX"

# Leg 10 — one registry fails: the other is still published, and the run fails.
: >"$COPY/vsce-down"
run_stage registries VSCE_PAT=v-secret OVSX_PAT=o-secret
assert_exit "a failed publish fails the stage" 1
assert_file_grep "the other registry was still attempted" "$LOG" '^ovsx publish ' -E
assert_file_grep "the failure names the registry" "$EVAL_ERR" 'failed on: marketplace'

eval_end

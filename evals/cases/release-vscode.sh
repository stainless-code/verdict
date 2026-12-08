#!/usr/bin/env bash
#
# The release's editor-extension stages: nothing for an unreleased commit, the
# .vsix attached to every release, a registry published to only when it is set
# up, and no credential on a command line or in a step that does not need it.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# A copy root holds only what the stage reads; every tool it would launch is a
# stub that logs its argv and which tokens it was handed.
COPY="$EVAL_SANDBOX/vscode-release"
LOG="$COPY/calls.log"
mkdir -p "$COPY/scripts" "$COPY/release" "$COPY/bin" \
  "$COPY/clients/vscode/scripts" "$COPY/clients/vscode/node_modules/.bin"
cp "$EVAL_ROOT/scripts/release.sh" "$COPY/scripts/"
cp "$EVAL_ROOT/release/contract.json" "$COPY/release/"
printf '{"version": "9.9.9"}\n' >"$COPY/package.json"
VSIX="verdict-9.9.9.vsix"

stub() { # $1 = path, $2 = name in the log, $3 = extra shell
  {
    printf '#!/usr/bin/env bash\n'
    printf 'echo "%s $* [${VSCE_PAT:+vsce}${OVSX_PAT:+ovsx}${GH_TOKEN:+gh}${ACTIONS_ID_TOKEN_REQUEST_TOKEN:+oidc}]" >>"%s"\n' "$2" "$LOG"
    printf '%s\n' "${3:-}"
  } >"$1"
  chmod +x "$1"
}

stub "$COPY/bin/git" git "case \"\$*\" in
  'rev-parse HEAD') echo 1111111111111111111111111111111111111111 ;;
  ls-remote*) cat '$COPY/tagged' ;;
esac"
stub "$COPY/bin/gh" gh "case \"\$1 \$2\" in
  'api repos/'*) cat '$COPY/assets' ;;
  'release upload') ;;
  'release download') ;;
  *) exit 64 ;;
esac"
stub "$COPY/bin/bun" bun
stub "$COPY/clients/vscode/node_modules/.bin/vsce" vsce "[ ! -f '$COPY/vsce-down' ]"
stub "$COPY/clients/vscode/node_modules/.bin/ovsx" ovsx
cat >"$COPY/clients/vscode/scripts/package.mjs" <<STUB
import { appendFileSync, writeFileSync } from "node:fs";
const held = ["VSCE_PAT", "OVSX_PAT", "GH_TOKEN", "ACTIONS_ID_TOKEN_REQUEST_TOKEN"].filter((n) => process.env[n]);
appendFileSync("$LOG", \`package [\${held.join("")}]\n\`);
writeFileSync(\`\${process.argv[2]}/$VSIX\`, "vsix");
STUB

# shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
run_stage() { # $1 = stage, $2... = extra environment
  local stage="$1"
  shift
  printf 'call log\n' >"$LOG"
  set +e
  env -u VSCE_PAT -u OVSX_PAT -u VSCE_TRUSTED_PUBLISHING PATH="$COPY/bin:$PATH" \
    GH_TOKEN=gh-secret ACTIONS_ID_TOKEN_REQUEST_TOKEN=id-secret "$@" \
    bash "$COPY/scripts/release.sh" "$stage" >"$EVAL_OUT" 2>"$EVAL_ERR"
  EVAL_STATUS=$?
  set -e
}

# Leg 1 — HEAD is not the released tag (a Version-PR run).
printf '2222222222222222222222222222222222222222\trefs/tags/v9.9.9^{}\n' >"$COPY/tagged"
: >"$COPY/assets"
for stage in vsix registries; do
  run_stage "$stage" VSCE_PAT=v-secret OVSX_PAT=o-secret
  assert_exit "$stage: an unreleased commit is a no-op" 0
  assert_file_nogrep "$stage: nothing was built or published for it" "$LOG" '^(gh|bun|package|vsce|ovsx)' -E
done

# Leg 2 — a release: the .vsix is built without any credential and attached.
printf '1111111111111111111111111111111111111111\trefs/tags/v9.9.9^{}\n' >"$COPY/tagged"
printf 'checksums.txt\n' >"$COPY/assets"
run_stage vsix
assert_exit "the vsix stage attaches" 0
assert_file_grep "the .vsix is attached to the release" "$LOG" "^gh release upload v9\.9\.9 .*/$VSIX " -E
assert_file_grep "the build step held no credential" "$LOG" '^package \[\]$' -E
assert_file_grep "the dependency install held no credential" "$LOG" '^bun install .*\[\]$' -E
assert_file_nogrep "the vsix stage publishes nowhere" "$LOG" '^(vsce|ovsx) ' -E

# Leg 3 — no registry set up: say so and succeed.
printf '%s\n' "$VSIX" >"$COPY/assets"
run_stage registries
assert_exit "a release with no registry set up succeeds" 0
assert_file_nogrep "no registry was published to" "$LOG" '^(vsce|ovsx|bun) ' -E
assert_file_grep "the Marketplace skip is a notice" "$EVAL_OUT" '::notice::VSCE_TRUSTED_PUBLISHING and VSCE_PAT are not set'
assert_file_grep "the Open VSX skip is a notice" "$EVAL_OUT" '::notice::OVSX_PAT is not set'

# Leg 4 — both tokens: publish the attached bytes, each with its own token.
run_stage registries VSCE_PAT=v-secret OVSX_PAT=o-secret
assert_exit "registry tokens publish" 0
assert_file_grep "the attached .vsix is downloaded" "$LOG" '^gh release download v9\.9\.9 ' -E
assert_file_nogrep "it is neither rebuilt nor re-uploaded" "$LOG" '^(package|gh release upload)' -E
assert_file_grep "the Marketplace gets only its token" "$LOG" "^vsce publish --packagePath .*/$VSIX --skip-duplicate \[vsce\]$" -E
assert_file_grep "Open VSX gets only its token" "$LOG" "^ovsx publish --packagePath .*/$VSIX --skip-duplicate \[ovsx\]$" -E
assert_file_grep "the dependency install held no credential" "$LOG" '^bun install .*\[\]$' -E
assert_file_nogrep "no token is on a command line" "$LOG" 'secret'

# Leg 5 — Trusted Publishing: only the Marketplace call sees the identity.
run_stage registries VSCE_TRUSTED_PUBLISHING=1 OVSX_PAT=o-secret
assert_exit "trusted publishing publishes" 0
assert_file_grep "the Marketplace gets only the identity" "$LOG" "^vsce publish --oidc --packagePath .*/$VSIX --skip-duplicate \[oidc\]$" -E
assert_file_grep "Open VSX never sees it" "$LOG" "^ovsx publish .* \[ovsx\]$" -E

# Leg 6 — one registry fails: the other is still published, and the run fails.
: >"$COPY/vsce-down"
run_stage registries VSCE_PAT=v-secret OVSX_PAT=o-secret
assert_exit "a failed publish fails the stage" 1
assert_file_grep "the other registry was still attempted" "$LOG" '^ovsx publish ' -E
assert_file_grep "the failure names the registry" "$EVAL_ERR" 'failed on: marketplace'

eval_end

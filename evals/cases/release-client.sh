#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

COPY="$EVAL_SANDBOX/client-release"
LOG="$COPY/calls.log"
mkdir -p "$COPY/scripts" "$COPY/release" "$COPY/bin" "$COPY/node_modules/.bin" "$COPY/vsix" \
  "$COPY/clients/ts/src" "$COPY/clients/ts/scripts" "$COPY/clients/ts/node_modules/.bin"
cp "$EVAL_ROOT/scripts/release.sh" "$EVAL_ROOT/scripts/release-notes.mjs" "$COPY/scripts/"
cp "$EVAL_ROOT/release/contract.json" "$COPY/release/"
printf '{"version": "9.9.9"}\n' >"$COPY/package.json"
printf '# changelog\n\n## 9.9.9\n\n- Alpha.\n' >"$COPY/CHANGELOG.md"
: >"$COPY/clients/ts/src/index.ts"
: >"$COPY/clients/ts/src/types.gen.ts"
printf 'vsix' >"$COPY/vsix/verdict-9.9.9.vsix"
HEAD_SHA=1111111111111111111111111111111111111111

stub() { # $1 = path, $2 = name in the log, $3 = extra shell
  {
    printf '#!/usr/bin/env bash\n'
    printf 'echo "%s $* [${GH_TOKEN:+gh}${TAP_GITHUB_TOKEN:+tap}${ACTIONS_ID_TOKEN_REQUEST_TOKEN:+oidc}]" >>"%s"\n' "$2" "$LOG"
    printf '%s\n' "${3:-}"
  } >"$1"
  chmod +x "$1"
}

stub "$COPY/bin/git" git "case \"\$*\" in
  'rev-parse HEAD' | 'rev-parse '*refs/tags/*) echo $HEAD_SHA ;;
  ls-remote*) cat '$COPY/tagged' ;;
esac"
stub "$COPY/bin/gh" gh "case \"\$*\" in
  'api repos/'*assets*) cat '$COPY/assets' ;;
  'api repos/'*body*) cat '$COPY/body' ;;
  'release edit '*)
    while [ \$# -gt 0 ]; do
      if [ \"\$1\" = --notes-file ]; then cp \"\$2\" '$COPY/body'; fi
      shift
    done ;;
  'release download v9.9.9 --repo stainless-code/verdict --dir dist --clobber') ;;
  *) exit 64 ;;
esac"
stub "$COPY/bin/goreleaser" goreleaser
stub "$COPY/bin/bun" bun
# npm view lists every package. npm pack fails while $COPY/tarball-404 exists,
# unless it may answer from its cache, as npm 11.11.0 does.
stub "$COPY/bin/npm" npm "case \"\$1\" in
  view) echo 9.9.9 ;;
  pack) case \"\$*\" in *--prefer-online*) [ ! -f '$COPY/tarball-404' ] ;; esac ;;
esac"
: >"$COPY/tarball-404"
stub "$COPY/node_modules/.bin/changeset" changeset
stub "$COPY/clients/ts/node_modules/.bin/tsc" tsc "out=''
while [ \$# -gt 0 ]; do
  if [ \"\$1\" = --outDir ]; then out=\"\$2\"; fi
  shift
done
mkdir -p \"\$out\"
for name in index types.gen; do : >\"\$out/\$name.js\"; : >\"\$out/\$name.d.ts\"; done
if [ -f '$COPY/tsc-extra' ]; then : >\"\$out/surprise.js\"; fi"
cat >"$COPY/clients/ts/scripts/gen-ts-types.mjs" <<STUB
import { appendFileSync } from "node:fs";
appendFileSync("$LOG", "gen-check\n");
STUB
cat >"$COPY/scripts/publish-npm.mjs" <<STUB
import { appendFileSync } from "node:fs";
appendFileSync("$LOG", \`publish-npm \${process.argv.slice(2).join(" ")}\n\`);
STUB

(cd "$COPY" && node - <<'EOF') >"$COPY/assets"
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
  env -u VERDICT_CLIENT_DIR -u VERDICT_VSIX -u TAP_PUSH -u GITHUB_OUTPUT PATH="$COPY/bin:$PATH" \
    GH_TOKEN=gh-secret TAP_GITHUB_TOKEN=tap-secret ACTIONS_ID_TOKEN_REQUEST_TOKEN=id-secret \
    VERDICT_VSIX_DIR="$COPY/vsix" "$@" \
    bash "$COPY/scripts/release.sh" "$stage" >"$EVAL_OUT" 2>"$EVAL_ERR"
  EVAL_STATUS=$?
  set -e
}

BUILT="$COPY/built"
run_stage client VERDICT_CLIENT_DIR="$BUILT"
assert_exit "the client stage builds" 0
assert_eq "it leaves the files of both sources" "index.d.ts index.js types.gen.d.ts types.gen.js" \
  "$(cd "$BUILT" && echo *)"
assert_file_grep "the generated types were checked" "$LOG" '^gen-check$' -E
assert_file_grep "the compiler install held no credential" "$LOG" \
  '^bun install --cwd clients/ts --frozen-lockfile --ignore-scripts \[\]$' -E
assert_file_grep "the compiler held no credential" "$LOG" "^tsc -p clients/ts/tsconfig\.json --outDir $BUILT \[\]\$" -E
assert_file_nogrep "the client stage writes and publishes nowhere" "$LOG" '^(gh|git|npm|publish-npm) ' -E

: >"$COPY/tsc-extra"
run_stage client VERDICT_CLIENT_DIR="$COPY/surprised"
assert_exit "an unexpected compiled file fails the build" 1
assert_file_grep "the refusal names the directory" "$EVAL_ERR" "$COPY/surprised"
rm "$COPY/tsc-extra"

variant() { # $1 = name; leaves a copy of the good directory
  rm -rf "${COPY:?}/$1"
  cp -R "$BUILT" "$COPY/$1"
}
mkdir -p "$COPY/empty"
variant short
rm "$COPY/short/types.gen.d.ts"
variant extra
: >"$COPY/extra/package.json"
variant nested
mkdir "$COPY/nested/sub"
variant linked
rm "$COPY/linked/index.js"
ln -s "$BUILT/index.js" "$COPY/linked/index.js"
variant folder
rm "$COPY/folder/index.js"
mkdir "$COPY/folder/index.js"
ln -s "$BUILT" "$COPY/whole-link"
for dir in empty short extra nested linked folder whole-link never-made; do
  for stage in tag npm; do
    if [ "$stage" = tag ]; then : >"$COPY/tagged"; fi
    run_stage "$stage" VERDICT_CLIENT_DIR="$COPY/$dir"
    assert_exit "$dir: the $stage stage refuses" 1
    assert_file_grep "$dir: the $stage refusal names the file or directory" "$EVAL_ERR" "$COPY/$dir"
    assert_file_nogrep "$dir: the $stage stage pushed and published nothing" "$LOG" '^(git( -c [^ ]+)* push|publish-npm) ' -E
  done
done
: >"$COPY/tagged"
run_stage tag
assert_exit "no directory: the tag stage refuses" 1
assert_file_grep "the refusal names the variable" "$EVAL_ERR" 'VERDICT_CLIENT_DIR is not set'
assert_file_nogrep "no directory: no tag was pushed" "$LOG" '^git( -c [^ ]+)* push' -E
run_stage all VERDICT_CLIENT_DIR="$COPY/extra"
assert_exit "the whole release refuses a bad client first" 1
assert_file_nogrep "nothing was tagged, released or published" "$LOG" \
  '^(changeset|git( -c [^ ]+)* push|gh|publish-npm|goreleaser release) ' -E

printf '%s\trefs/tags/v9.9.9^{}\n' "$HEAD_SHA" >"$COPY/tagged"
: >"$COPY/body"
run_stage all VERDICT_CLIENT_DIR="$BUILT"
assert_exit "the release run succeeds with the built client" 0
assert_file_grep "npm publishing is handed that directory" "$LOG" \
  "^publish-npm --skip-existing --require-client --client-dist=$BUILT\$" -E
assert_file_nogrep "the release run installed and compiled nothing" "$LOG" '^(bun|tsc|gen-check)( |$)' -E

run_stage npm VERDICT_CLIENT_DIR="$BUILT"
assert_exit "listed packages whose tarball is a 404: the npm stage runs" 0
assert_file_grep "they do not count as published" "$LOG" '^publish-npm ' -E
rm "$COPY/tarball-404"
run_stage npm VERDICT_CLIENT_DIR="$BUILT"
assert_exit "every tarball served: the npm stage runs" 0
assert_file_nogrep "nothing is published again" "$LOG" '^publish-npm ' -E

eval_end

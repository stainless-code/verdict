#!/usr/bin/env bash
# A push to main without a changeset runs release.sh for a version that is out
# already, from an earlier commit. That is no failure, so it ends with 0 before
# it changes anything. Where the release is not whole, or its tag is on no
# earlier commit, it refuses as it always did.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

COPY="$EVAL_SANDBOX/already-out"
REMOTE="$EVAL_SANDBOX/already-out-remote.git"
LOG="$EVAL_SANDBOX/already-out-calls.log"
ASSETS="$EVAL_SANDBOX/already-out-assets"
UNSERVED="$EVAL_SANDBOX/already-out-unserved"
SLUG="$(jq -r .repo "$EVAL_ROOT/release/contract.json")"
WRAPPER="$(jq -r .npm.wrapper "$EVAL_ROOT/release/contract.json")"
PLATFORM="$(jq -r '.archives[-1].npmPackage' "$EVAL_ROOT/release/contract.json")"
mkdir -p "$COPY/scripts" "$COPY/release" "$COPY/node_modules/.bin" "$COPY/clients/ts/src" \
  "$EVAL_SANDBOX/already-out-bin" "$EVAL_SANDBOX/already-out-client" "$EVAL_SANDBOX/already-out-vsix"
BIN="$EVAL_SANDBOX/already-out-bin"
cp "$EVAL_ROOT/scripts/release.sh" "$EVAL_ROOT/scripts/release-notes.mjs" "$COPY/scripts/"
cp "$EVAL_ROOT/release/contract.json" "$COPY/release/"
printf '{"version": "9.9.9"}\n' >"$COPY/package.json"
printf '# changelog\n\n## 9.9.9\n\n- Alpha.\n' >"$COPY/CHANGELOG.md"
printf 'node_modules/\n' >"$COPY/.gitignore"
: >"$COPY/clients/ts/src/index.ts"
for ext in js d.ts; do : >"$EVAL_SANDBOX/already-out-client/index.$ext"; done
printf 'vsix' >"$EVAL_SANDBOX/already-out-vsix/verdict-9.9.9.vsix"

stub() { # NAME, its script on stdin; every call is logged
  { printf '#!/usr/bin/env bash\necho "%s $*" >>"%s"\n' "$1" "$LOG"; cat; } >"$2/$1"
  chmod +x "$2/$1"
}
stub changeset "$COPY/node_modules/.bin" <<'EOF'
git rev-parse -q --verify refs/tags/v9.9.9 >/dev/null || git tag v9.9.9
EOF
stub goreleaser "$BIN" <<'EOF'
[ "$1" = check ]
EOF
stub gh "$BIN" <<EOF
case "\$*" in
  "api repos/$SLUG/releases/tags/v9.9.9 --jq .assets[].name")
    [ -s "$ASSETS" ] || { echo "gh: \$(cat "$ASSETS.error")" >&2; exit 1; }
    cat "$ASSETS" ;;
  *) echo "fixture: unexpected gh \$*" >&2; exit 97 ;;
esac
EOF
stub npm "$BIN" <<EOF
[ "\$1 \$3" = "view version" ] || { echo "fixture: unexpected npm \$*" >&2; exit 97; }
case "\$(cat "$UNSERVED")" in
  "\$2") exit 0 ;; # as npm answers for a version it does not have
  down) echo "npm error network" >&2; exit 1 ;;
esac
echo "\${2##*@}"
EOF

REAL_GIT="$(command -v git)"
UNPEELED="$EVAL_SANDBOX/already-out-unpeeled"
stub git "$BIN" <<EOF
case "\$*" in
  "ls-remote --tags origin refs/tags/v9.9.9^{}")
    if [ -e "$UNPEELED" ]; then echo "fatal: unable to access" >&2; exit 128; fi ;;
esac
exec "$REAL_GIT" "\$@"
EOF
sed -i.orig '/^echo /d' "$BIN/git" # not one of the calls that count
git init --quiet --bare "$REMOTE"
git -C "$COPY" init --quiet
git -C "$COPY" remote add origin "file://$REMOTE"
git -C "$COPY" add -A
commit() { git -C "$COPY" commit --quiet --allow-empty -m "$1"; git -C "$COPY" rev-parse HEAD; }
RELEASED="$(commit "chore: version packages")"
HEAD_SHA="$(commit "ci: a change without a changeset")"
BESIDE="$(git -C "$COPY" commit-tree "$RELEASED^{tree}" -p "$RELEASED" -m "on no line to main")"

# released COMMIT puts the whole release of 9.9.9 from COMMIT out.
released() {
  git -C "$COPY" tag -f -a -m v9.9.9 v9.9.9 "$1" >/dev/null # annotated, as changesets makes them
  git -C "$COPY" push --quiet --force origin refs/tags/v9.9.9
  (cd "$COPY" && node - <<'EOF') >"$ASSETS"
const c = require("./release/contract.json");
const named = (file) => file.replaceAll("{version}", "9.9.9");
for (const { file } of c.archives) console.log(named(file) + "\n" + named(file) + c.sbomSuffix);
for (const file of [c.checksums, c.signatureBundle, c.commit, "install.sh", "install.ps1", c.vsix]) console.log(named(file));
EOF
  : >"$UNSERVED"
}
# shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
release() {
  : >"$LOG"
  set +e
  env -u GITHUB_TOKEN -u TAP_PUSH PATH="$BIN:$PATH" GITHUB_REPOSITORY="$SLUG" \
    VERDICT_CLIENT_DIR="$EVAL_SANDBOX/already-out-client" VERDICT_VSIX_DIR="$EVAL_SANDBOX/already-out-vsix" \
    bash "$COPY/scripts/release.sh" >"$EVAL_OUT" 2>"$EVAL_ERR"
  EVAL_STATUS=$?
  set -e
}
remote_tag() { git -C "$REMOTE" rev-parse -q --verify 'refs/tags/v9.9.9^{commit}' 2>/dev/null || true; }
# What may run without changing a release: everything else would.
changes() { grep -vE '^(gh api |npm view |goreleaser check$|changeset git-tag$)' "$LOG" || true; }

refuses() { # WHAT, COMMIT of the tag
  release
  assert_exit "$1: refused" 1
  assert_file_grep "$1: for the reason it always gave" "$EVAL_ERR" "tag v9.9.9 points at $2, not HEAD $HEAD_SHA" -F
  assert_eq "$1: the tag stays" "$2" "$(remote_tag)"
  assert_eq "$1: nothing is built, deleted or uploaded" "" "$(changes)"
}

released "$RELEASED"
release
assert_exit "a version that is out, from an earlier commit, is no failure" 0
assert_file_grep "it says so" "$EVAL_OUT" "v9.9.9 is out already, from $RELEASED" -F
assert_eq "it only looked" "" "$(grep -vE '^(gh api |npm view )' "$LOG" || true)"
assert_eq "it asked npm for every package" "$(($(jq '.archives | length' "$COPY/release/contract.json") + 1))" \
  "$(grep -c '^npm view ' "$LOG")"
assert_eq "the tag stays" "$RELEASED" "$(remote_tag)"

released "$BESIDE"
refuses "a tag on a commit that main does not have" "$BESIDE"

released "$RELEASED"
grep -v '^install\.ps1$' "$ASSETS" >"$ASSETS.less"
mv "$ASSETS.less" "$ASSETS"
refuses "a release without one of its files" "$RELEASED"
assert_file_grep "it names the file" "$EVAL_ERR" "install.ps1"

released "$RELEASED"
: >"$ASSETS"
echo "Not Found (HTTP 404)" >"$ASSETS.error"
refuses "a tag without a release" "$RELEASED"

for name in "$PLATFORM" "$WRAPPER"; do
  released "$RELEASED"
  echo "$name@9.9.9" >"$UNSERVED"
  refuses "a version npm does not have for $name" "$RELEASED"
  assert_file_grep "it names $name" "$EVAL_ERR" "$name@9.9.9 is not on npm" -F
done

released "$RELEASED"
echo down >"$UNSERVED"
refuses "npm does not answer" "$RELEASED"

released "$RELEASED"
: >"$ASSETS"
echo "Server Error (HTTP 502)" >"$ASSETS.error"
release
assert_exit "GitHub does not answer: refused" 1
assert_eq "GitHub does not answer: nothing changes" "" "$(changes)"

released "$HEAD_SHA"
release
assert_file_nogrep "a second run of the release itself goes on as before" "$EVAL_OUT" "is out already"
assert_file_grep "it looks at its tag" "$EVAL_OUT" "tag v9.9.9 already on origin at $HEAD_SHA" -F
# An annotated tag has an id of its own. Where origin names only that one, it is
# still the tag of this commit.
touch "$UNPEELED"
release
assert_exit "its own tag is known by either id, and refused as before" 1
assert_stream_nogrep "nobody calls that released" "$EVAL_OUT" "is out already"

eval_end

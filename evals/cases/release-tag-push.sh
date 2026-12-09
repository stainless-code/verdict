#!/usr/bin/env bash
#
# The release job's checkout persists no credential, so the tag push answers
# git's credential request from GITHUB_TOKEN in the environment: the tag lands
# on the remote, git is handed the token through the helper alone, and the token
# is in no argv, no output, no log and no file. Without GITHUB_TOKEN, as in a
# local run, git is given no helper and keeps its ambient credentials.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# A copy root holds only what the tag stage reads, as a real repository with a
# local bare remote; git is a wrapper that logs its argv, and on a push also
# asks real git what the credential config would answer, as an HTTPS remote
# would.
COPY="$EVAL_SANDBOX/tag-push"
REMOTE="$EVAL_SANDBOX/tag-push-remote.git"
LOG="$COPY/calls.log"
ASKED="$EVAL_SANDBOX/tag-push-asked.txt"
SECRET=tagpush-sentinel-5d1c9e
REAL_GIT="$(command -v git)"
mkdir -p "$COPY/scripts" "$COPY/release" "$COPY/bin" "$COPY/node_modules/.bin" \
  "$COPY/clients/ts/src" "$COPY/client" "$COPY/vsix"
cp "$EVAL_ROOT/scripts/release.sh" "$EVAL_ROOT/scripts/release-notes.mjs" "$COPY/scripts/"
cp "$EVAL_ROOT/release/contract.json" "$COPY/release/"
printf '{"version": "9.9.9"}\n' >"$COPY/package.json"
printf '# changelog\n\n## 9.9.9\n\n- Alpha.\n' >"$COPY/CHANGELOG.md"
: >"$COPY/clients/ts/src/index.ts"
for ext in js d.ts; do : >"$COPY/client/index.$ext"; done
printf 'vsix' >"$COPY/vsix/verdict-9.9.9.vsix"

"$REAL_GIT" init --quiet --bare "$REMOTE"
"$REAL_GIT" -C "$COPY" init --quiet
"$REAL_GIT" -C "$COPY" remote add origin "file://$REMOTE"
"$REAL_GIT" -C "$COPY" add -A
"$REAL_GIT" -C "$COPY" commit --quiet -m seed
HEAD_SHA="$("$REAL_GIT" -C "$COPY" rev-parse HEAD)"

cat >"$COPY/bin/git" <<STUB
#!/usr/bin/env bash
echo "git \$*" >>"$LOG"
if [ "\${1:-}" = push ]; then
  printf 'protocol=https\nhost=github.example.invalid\n\n' |
    GIT_TERMINAL_PROMPT=0 "$REAL_GIT" credential fill >"$ASKED" 2>&1 || true
fi
exec "$REAL_GIT" "\$@"
STUB
chmod +x "$COPY/bin/git"
# changeset git-tag makes the local tag at HEAD.
printf '#!/usr/bin/env bash\ngit rev-parse -q --verify refs/tags/v9.9.9 >/dev/null || git tag v9.9.9\n' >"$COPY/node_modules/.bin/changeset"
chmod +x "$COPY/node_modules/.bin/changeset"

# shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
run_tag() { # $@ = extra environment
  : >"$LOG"
  : >"$ASKED"
  "$REAL_GIT" -C "$REMOTE" tag -d v9.9.9 >/dev/null 2>&1 || true
  set +e
  env -u GITHUB_TOKEN PATH="$COPY/bin:$PATH" VERDICT_CLIENT_DIR="$COPY/client" \
    VERDICT_VSIX_DIR="$COPY/vsix" "$@" \
    bash "$COPY/scripts/release.sh" tag >"$EVAL_OUT" 2>"$EVAL_ERR"
  EVAL_STATUS=$?
  set -e
}

# Leg 1 — with GITHUB_TOKEN, the tag reaches the remote and git was handed the
# token by the helper, from the environment.
run_tag GITHUB_TOKEN="$SECRET"
assert_exit "the tag stage succeeds with GITHUB_TOKEN set" 0
assert_eq "the tag is on the remote at HEAD" "$HEAD_SHA" \
  "$("$REAL_GIT" -C "$REMOTE" rev-parse 'refs/tags/v9.9.9^{commit}' 2>/dev/null || true)"
assert_file_grep "the push carries no option or URL of its own" "$LOG" '^git push origin refs/tags/v9\.9\.9$' -E
assert_file_grep "git was answered with the fixed user" "$ASKED" '^username=x-access-token$' -E
assert_file_grep "git was answered with the token" "$ASKED" "^password=$SECRET\$" -E
assert_file_nogrep "the token is in no git argv" "$LOG" "$SECRET"
assert_stream_nogrep "the token is in no output" "$EVAL_OUT" "$SECRET"
assert_stream_nogrep "the token is in no error output" "$EVAL_ERR" "$SECRET"
assert_eq "the token is in no file of the checkout" "" \
  "$(grep -rl -- "$SECRET" "$COPY" 2>/dev/null || true)"
assert_eq "the token is in no file of the remote" "" "$(grep -rl -- "$SECRET" "$REMOTE" 2>/dev/null || true)"
assert_eq "git config persists no credential helper" "" \
  "$("$REAL_GIT" -C "$COPY" config --local --get-all credential.helper 2>/dev/null || true)"

# Leg 2 — a local run has no GITHUB_TOKEN: the same push, and git is given no
# helper, so it keeps whatever credentials it already has.
run_tag
assert_exit "the tag stage succeeds without GITHUB_TOKEN" 0
assert_eq "the tag is on the remote again" "$HEAD_SHA" \
  "$("$REAL_GIT" -C "$REMOTE" rev-parse 'refs/tags/v9.9.9^{commit}' 2>/dev/null || true)"
assert_file_grep "the push is the same" "$LOG" '^git push origin refs/tags/v9\.9\.9$' -E
assert_file_grep "git had no answer to give" "$ASKED" 'terminal prompts disabled'
assert_stream_nogrep "git was answered with no password" "$ASKED" '^password=' -E

eval_end

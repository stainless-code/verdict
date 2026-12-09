#!/usr/bin/env bash
#
# The release job's checkout persists no credential, so the tag push answers
# git's credential request from GITHUB_TOKEN in the environment: the tag lands
# on the repository the workflow runs for, named by URL, git is handed the token
# through the helper alone and for github.com alone, and the token is in no
# argv, no output, no log and no file. Earlier steps of the job can rewrite the
# checkout, so a planted pre-push hook does not run, system config is not read,
# and a url.*.insteadOf or pushInsteadOf refuses the push before git is asked
# for a credential. Without GITHUB_TOKEN, as in a local run, git is given no
# helper and keeps its ambient credentials.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# A copy root holds only what the tag stage reads, as a real repository with a
# local bare remote; git is a wrapper that logs its argv, serves the release URL
# from that remote and refuses any other network URL, and on a push also asks
# real git what the credential config would answer for github.com and for
# another host, as an HTTPS remote would. The operator's global config is not
# read; a system config, which the job's earlier steps could write, redirects
# any push to the release remote to a second bare remote.
COPY="$EVAL_SANDBOX/tag-push"
REMOTE="$EVAL_SANDBOX/tag-push-remote.git"
ELSEWHERE="$EVAL_SANDBOX/tag-push-elsewhere.git"
LOG="$COPY/calls.log"
ASKED="$EVAL_SANDBOX/tag-push-asked"
HOOKED="$EVAL_SANDBOX/tag-push-hook-ran.txt"
SYSTEM_CONFIG="$EVAL_SANDBOX/tag-push-system.gitconfig"
SECRET=tagpush-sentinel-5d1c9e
REAL_GIT="$(command -v git)"
SLUG="$(jq -r .repo "$EVAL_ROOT/release/contract.json")"
URL="https://github.com/$SLUG.git"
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
"$REAL_GIT" init --quiet --bare "$ELSEWHERE"
"$REAL_GIT" -C "$COPY" init --quiet
"$REAL_GIT" -C "$COPY" remote add origin "file://$REMOTE"
"$REAL_GIT" -C "$COPY" add -A
"$REAL_GIT" -C "$COPY" commit --quiet -m seed
HEAD_SHA="$("$REAL_GIT" -C "$COPY" rev-parse HEAD)"
printf '[url "file://%s"]\n\tpushInsteadOf = file://%s\n' "$ELSEWHERE" "$REMOTE" >"$SYSTEM_CONFIG"
printf '#!/bin/sh\nenv >"%s"\n' "$HOOKED" >"$COPY/.git/hooks/pre-push"
chmod +x "$COPY/.git/hooks/pre-push"

cat >"$COPY/bin/git" <<STUB
#!/usr/bin/env bash
echo "git \$*" >>"$LOG"
args=()
for arg in "\$@"; do
  case "\$arg" in
  push)
    for host in github.com github.example.invalid; do
      printf 'protocol=https\nhost=%s\n\n' "\$host" |
        GIT_TERMINAL_PROMPT=0 "$REAL_GIT" credential fill >"$ASKED.\$host" 2>&1 || true
    done
    args+=(push) ;;
  "$URL") args+=("file://$REMOTE") ;;
  *://*) echo "fixture: no network: \$arg" >&2; exit 97 ;;
  *) args+=("\$arg") ;;
  esac
done
exec "$REAL_GIT" "\${args[@]}"
STUB
chmod +x "$COPY/bin/git"
# changeset git-tag makes the local tag at HEAD.
printf '#!/usr/bin/env bash\ngit rev-parse -q --verify refs/tags/v9.9.9 >/dev/null || git tag v9.9.9\n' >"$COPY/node_modules/.bin/changeset"
chmod +x "$COPY/node_modules/.bin/changeset"

# shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
run_tag() { # $@ = extra environment
  : >"$LOG"
  : >"$ASKED.github.com"
  : >"$ASKED.github.example.invalid"
  rm -f "$HOOKED"
  "$REAL_GIT" -C "$REMOTE" tag -d v9.9.9 >/dev/null 2>&1 || true
  "$REAL_GIT" -C "$ELSEWHERE" tag -d v9.9.9 >/dev/null 2>&1 || true
  set +e
  # The harness reads no system config; this case plants one, as a step with
  # sudo on a hosted runner could.
  env -u GITHUB_TOKEN -u GIT_CONFIG_COUNT -u GIT_CONFIG_NOSYSTEM PATH="$COPY/bin:$PATH" VERDICT_CLIENT_DIR="$COPY/client" \
    VERDICT_VSIX_DIR="$COPY/vsix" GITHUB_REPOSITORY="$SLUG" \
    GIT_CONFIG_GLOBAL="$EVAL_SANDBOX/tag-push-global.gitconfig" GIT_CONFIG_SYSTEM="$SYSTEM_CONFIG" "$@" \
    bash "$COPY/scripts/release.sh" tag >"$EVAL_OUT" 2>"$EVAL_ERR"
  EVAL_STATUS=$?
  set -e
}
: >"$EVAL_SANDBOX/tag-push-global.gitconfig"
remote_tag() { "$REAL_GIT" -C "$1" rev-parse -q --verify 'refs/tags/v9.9.9^{commit}' 2>/dev/null || true; }
PUSH='^git -c core\.hooksPath=/dev/null push https://github\.com/'"${SLUG//./\\.}"'\.git refs/tags/v9\.9\.9$'

# Leg 1 — with GITHUB_TOKEN, the tag reaches the release repository and git was
# handed the token by the helper, from the environment, for github.com alone.
# The planted hook and the system config's redirect were not followed.
run_tag GITHUB_TOKEN="$SECRET"
assert_exit "the tag stage succeeds with GITHUB_TOKEN set" 0
assert_eq "the tag is on the release remote at HEAD" "$HEAD_SHA" "$(remote_tag "$REMOTE")"
assert_eq "the system config's redirect got no tag" "" "$(remote_tag "$ELSEWHERE")"
assert_file_grep "the push names the release repository by URL and runs no hook" "$LOG" "$PUSH" -E
assert_file_grep "git was answered with the fixed user" "$ASKED.github.com" '^username=x-access-token$' -E
assert_file_grep "git was answered with the token" "$ASKED.github.com" "^password=$SECRET\$" -E
assert_file_grep "another host has no answer" "$ASKED.github.example.invalid" 'terminal prompts disabled'
assert_stream_nogrep "another host gets no token" "$ASKED.github.example.invalid" "$SECRET"
assert_eq "the planted pre-push hook did not run" "no" "$([ -e "$HOOKED" ] && echo yes || echo no)"
assert_file_nogrep "the token is in no git argv" "$LOG" "$SECRET"
assert_stream_nogrep "the token is in no output" "$EVAL_OUT" "$SECRET"
assert_stream_nogrep "the token is in no error output" "$EVAL_ERR" "$SECRET"
assert_eq "the token is in no file of the checkout" "" \
  "$(grep -rl -- "$SECRET" "$COPY" 2>/dev/null || true)"
assert_eq "the token is in no file of the remote" "" "$(grep -rl -- "$SECRET" "$REMOTE" 2>/dev/null || true)"
assert_eq "git config persists no credential helper" "" \
  "$("$REAL_GIT" -C "$COPY" config --local --get-all credential.helper 2>/dev/null || true)"

# Leg 2 — a URL rewrite in the checkout's config or in the environment's would
# redirect even an explicit URL: the push is refused before git asks for a
# credential.
"$REAL_GIT" -C "$COPY" config url.https://github.example.invalid/.insteadOf https://github.com/
run_tag GITHUB_TOKEN="$SECRET"
assert_exit "an insteadOf in the checkout's config refuses the push" 1
assert_file_grep "the refusal names the rewrite" "$EVAL_ERR" 'insteadof'
"$REAL_GIT" -C "$COPY" config --unset url.https://github.example.invalid/.insteadOf
assert_eq "the refused push never ran" "" "$(grep ' push ' "$LOG" || true)"
assert_eq "the refused push asked for no credential" "" "$(cat "$ASKED.github.com" "$ASKED.github.example.invalid")"
assert_eq "the refused tag is on no remote" "" "$(remote_tag "$REMOTE")$(remote_tag "$ELSEWHERE")"
run_tag GITHUB_TOKEN="$SECRET" GIT_CONFIG_COUNT=1 \
  GIT_CONFIG_KEY_0=url.https://github.example.invalid/.pushInsteadOf GIT_CONFIG_VALUE_0=https://github.com/
assert_exit "a pushInsteadOf in the environment refuses the push" 1
assert_eq "that push never ran either" "" "$(grep ' push ' "$LOG" || true)"

# Leg 3 — GITHUB_REPOSITORY names the repository the tag goes to: empty, the
# push is refused rather than sent to origin.
run_tag GITHUB_TOKEN="$SECRET" GITHUB_REPOSITORY=
assert_exit "an empty GITHUB_REPOSITORY refuses the push" 1
assert_eq "no push ran without a repository" "" "$(grep ' push ' "$LOG" || true)"

# Leg 4 — a local run has no GITHUB_TOKEN: the same push, and git is given no
# helper, so it keeps whatever credentials it already has.
run_tag
assert_exit "the tag stage succeeds without GITHUB_TOKEN" 0
assert_eq "the tag is on the release remote again" "$HEAD_SHA" "$(remote_tag "$REMOTE")"
assert_file_grep "the push is the same" "$LOG" "$PUSH" -E
assert_eq "the planted pre-push hook did not run without a token either" "no" "$([ -e "$HOOKED" ] && echo yes || echo no)"
assert_file_grep "git had no answer to give" "$ASKED.github.com" 'terminal prompts disabled'
assert_stream_nogrep "git was answered with no password" "$ASKED.github.com" '^password=' -E

eval_end

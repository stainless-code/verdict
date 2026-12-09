#!/usr/bin/env bash
#
# Ready, pr-wait, and thread resolve on Bitbucket Cloud, which has no CLI: every
# read is one `curl` against the reserved host, and every call is a registered
# stub argv, so the case fails the moment the product shells something the stub
# does not model. Ready reads the pull request, its merge checks, its statuses,
# and its comments; a status of an older commit never counts. Resolve checks the
# signed-in account by uuid and writes one POST.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"
# shellcheck source=../lib/hoststub.sh
. "$HERE/../lib/hoststub.sh"

FIX="$EVAL_ROOT/evals/fixtures/bitbucket-gates"
HEAD="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
PR=7
DIR="$EVAL_SANDBOX/.verdict/state/$PR"
BASE="https://api.bitbucket.org/2.0/repositories/acme/app/pullrequests/$PR"
TOKEN="eval-token"
CONFIG="header = \"Authorization: Bearer $TOKEN\""
export BITBUCKET_TOKEN="$TOKEN"

hoststub_init curl
hoststub_prove_dead curl
hoststub_route curl "--config - -sf $BASE" "$FIX/pull-open.json" 0 "$CONFIG"
hoststub_route curl "--config - -sfL $BASE/mergeability/checks" "$FIX/merge-checks.json" 0 "$CONFIG"
hoststub_route curl "--config - -sfL $BASE/statuses?pagelen=100" "$FIX/statuses.json" 0 "$CONFIG"
hoststub_route curl "--config - -sfL $BASE/comments?pagelen=100" "$FIX/comments.json" 0 "$CONFIG"
hoststub_route curl "--config - -sf https://api.bitbucket.org/2.0/user" "$FIX/user.json" 0 "$CONFIG"
hoststub_route curl \
  "--config FILE -sS -i -H Content-Type: application/json -X POST --data-binary @- $BASE/comments/101/resolve" \
  "$FIX/resolve-answer.txt" 0 "$CONFIG"

mkdir -p "$DIR"
printf '{"provider":"bitbucket","number":7,"state":"open","author":"mate","head_sha":"%s","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}\n' \
  "$HEAD" >"$DIR/PR.json"
cp "$FIX/threads.json" "$DIR/threads.json"
cp "$FIX/findings.json" "$DIR/findings.json"

run_review ready acme/app "$PR" --json
assert_exit "ready stays advisory" 0
assert_envelope "ready envelope"
assert_json_field "the open pull request reads OPEN" OPEN '.data.state'
assert_json_field "git mergeability reads clean" MERGEABLE '.data.mergeable'
assert_json_field "no check blocks the merge" CLEAN '.data.mergeStateStatus'
assert_json_field "an older commit's failed status is not counted" 1 '.data.ci.total'
assert_json_field "and fails nothing" 0 '.data.ci.failing'
assert_json_field "the one inline thread is open" 1 '.data.threads_open'
assert_json_field "the open thread blocks" threads-open '.data.blockers[0].kind'
hoststub_argv_log curl "$EVAL_SANDBOX/ready-argvs.txt"
assert_eq "ready reads the pull request, merge checks, statuses, and comments" 4 "$(hoststub_count curl)"

: >"$HOSTSTUB_LOG"
rm -f "$DIR/.ready.err"
run_review pr-wait acme/app "$PR" --provider bitbucket --until checks-green --timeout 5s --json
assert_exit "checks-green is met by the head's own statuses" 0
assert_json_field "typed condition result" condition-met '.data.outcome'
assert_json_field "the snapshot names the head in full" "$HEAD" '.data.snapshot.head'
assert_eq "the wait read the pull request and its statuses" 2 "$(hoststub_count curl)"
if [ -e "$DIR/.ready.err" ]; then bad "bitbucket pr-wait staged a probe file"; else good "bitbucket pr-wait writes no local file"; fi

: >"$HOSTSTUB_LOG"
run_review threads resolve acme/app "$PR" --json
assert_exit "real resolve" 0
assert_envelope "real resolve envelope"
assert_json_field "resolve closes the self-authored addressed thread" 101 '.data.resolved[0]'
hoststub_argv_log curl "$EVAL_SANDBOX/argv.log"
assert_file_eq "the self-login read plus the one write are the literal argvs" "$FIX/expected-resolve-argvs.txt" "$EVAL_SANDBOX/argv.log"
assert_file_nogrep "no argv carries the token" "$EVAL_SANDBOX/argv.log" "$TOKEN" -F

hoststub_assert_all_routed
eval_end

#!/usr/bin/env bash
#
# Ready, pr-wait, and thread resolve on Forgejo, which has no CLI: every read is
# one `curl` against a reserved `.invalid` host, and every call is a registered
# stub argv, so the case fails the moment the product shells something the stub
# does not model. Ready reads the pull request, the head's commit statuses, the
# review list, and each review's comments. Forgejo has no resolve call, so
# `threads resolve` refuses before it shells anything.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"
# shellcheck source=../lib/hoststub.sh
. "$HERE/../lib/hoststub.sh"

FIX="$EVAL_ROOT/evals/fixtures/forgejo-gates"
HEAD="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
PR=7
DIR="$EVAL_SANDBOX/.verdict/state/$PR"
PULL="https://forgejo.invalid/api/v1/repos/acme/app/pulls/$PR"
STATUS="https://forgejo.invalid/api/v1/repos/acme/app/commits/$HEAD/status?limit=50&page=1"
TOKEN="eval-token"
CONFIG="header = \"Authorization: token $TOKEN\""
export FORGEJO_HOST="https://forgejo.invalid"
export FORGEJO_TOKEN="$TOKEN"

# The list walks read headers: a total says where each list ends.
paged() {
  local out="$1" body="$2"
  {
    printf 'HTTP/2 200 \r\nx-total-count: 1\r\n\r\n'
    cat "$body"
  } >"$out"
}
paged "$EVAL_SANDBOX/reviews-page.http" "$FIX/reviews.json"
paged "$EVAL_SANDBOX/status-page.http" "$FIX/statuses.json"

hoststub_init curl
hoststub_prove_dead curl
hoststub_route curl "--config - -sf $PULL" "$FIX/pull-open.json" 0 "$CONFIG"
hoststub_route curl "--config - -sf -i $STATUS" "$EVAL_SANDBOX/status-page.http" 0 "$CONFIG"
hoststub_route curl "--config - -sf -i $PULL/reviews?limit=50&page=1" "$EVAL_SANDBOX/reviews-page.http" 0 "$CONFIG"
hoststub_route curl "--config - -sf $PULL/reviews/301/comments" "$FIX/comments.json" 0 "$CONFIG"

mkdir -p "$DIR"
printf '{"provider":"forgejo","number":7,"state":"open","author":"mate","head_sha":"%s","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}\n' \
  "$HEAD" >"$DIR/PR.json"
cp "$FIX/threads.json" "$DIR/threads.json"
cp "$FIX/findings.json" "$DIR/findings.json"

run_review ready acme/app "$PR" --json
assert_exit "ready stays advisory" 0
assert_envelope "ready envelope"
assert_json_field "the open pull request reads OPEN" OPEN '.data.state'
assert_json_field "a mergeable pull request reads MERGEABLE" MERGEABLE '.data.mergeable'
assert_json_field "the head's one status counts" 1 '.data.ci.total'
assert_json_field "and fails nothing" 0 '.data.ci.failing'
assert_json_field "the one inline thread is open" 1 '.data.threads_open'
assert_json_field "the open thread blocks" threads-open '.data.blockers[0].kind'
hoststub_argv_log curl "$EVAL_SANDBOX/ready-argvs.txt"
assert_file_nogrep "no argv carries the token" "$EVAL_SANDBOX/ready-argvs.txt" "$TOKEN" -F

hoststub_assert_all_routed
: >"$HOSTSTUB_LOG"
rm -f "$DIR/.ready.err"
run_review pr-wait acme/app "$PR" --provider forgejo --until checks-green --timeout 5s --json
assert_exit "checks-green is met by the head's own statuses" 0
assert_json_field "typed condition result" condition-met '.data.outcome'
assert_json_field "the snapshot names the head in full" "$HEAD" '.data.snapshot.head'
if [ -e "$DIR/.ready.err" ]; then bad "forgejo pr-wait staged a probe file"; else good "forgejo pr-wait writes no local file"; fi

hoststub_assert_all_routed
: >"$HOSTSTUB_LOG"
run_review threads resolve acme/app "$PR" --json
assert_exit "forgejo has no resolve call" 1
assert_json_field "the refusal is typed" provider-unimplemented '.error.code'
assert_json_field "the refusal names the missing mutation" true '.error.message | contains("no-resolve-mutation")'
assert_eq "the refusal shells no curl" 0 "$(hoststub_count curl)"

hoststub_assert_all_routed
eval_end

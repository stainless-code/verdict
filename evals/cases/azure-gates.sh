#!/usr/bin/env bash
#
# Ready, pr-wait, and thread resolve on Azure DevOps, which has no review CLI:
# every read and write is one `az rest` call against the organization, and every
# call is a registered stub argv, so the case fails the moment the product
# shells something the stub does not model. Ready reads the pull request, the
# newest iteration, the head's statuses, the blocking policy evaluations, and
# the threads; an approved build only counts once a status for the newest
# iteration vouches for it, and a review-style policy is never CI. Resolve checks
# the signed-in account by id and writes one PATCH, its body staged in a private
# file.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"
# shellcheck source=../lib/hoststub.sh
. "$HERE/../lib/hoststub.sh"

FIX="$EVAL_ROOT/evals/fixtures/azure-gates"
HEAD="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
PROJECT="8d5b0f1e-3a77-4c0e-9d3b-0a1b2c3d4e5f"
PR=7
DIR="$EVAL_SANDBOX/.verdict/state/$PR"
ORG="https://dev.azure.com/acme"
BASE="$ORG/acme/_apis/git/repositories/app/pullRequests/$PR"
READ="rest --method get --resource 499b84ac-1321-427f-aa17-267ca6975798 --url"
PATCH="rest --method patch --resource 499b84ac-1321-427f-aa17-267ca6975798 --url"
export AZURE_DEVOPS_ORG="$ORG"
# No token ever reaches verdict: `az` holds the login. A planted value proves
# none of it rides an argv.
export AZURE_DEVOPS_EXT_PAT="eval-secret-pat"

hoststub_init az
hoststub_prove_dead az
hoststub_route az "$READ $BASE?api-version=7.1" "$FIX/pull-open.json"
hoststub_route az "$READ $BASE/iterations?api-version=7.1" "$FIX/iterations.json"
hoststub_route az "$READ $BASE/statuses?api-version=7.1" "$FIX/statuses.json"
hoststub_route az "$READ $ORG/acme/_apis/policy/evaluations?artifactId=vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2F$PROJECT%2F$PR&\$top=101&api-version=7.1-preview.1" \
  "$FIX/evaluations.json"
hoststub_route az "$READ $BASE/threads?api-version=7.1" "$FIX/threads.json"
hoststub_route az "$READ $ORG/_apis/connectionData?api-version=7.1-preview.1" "$FIX/user.json"
hoststub_route az "$PATCH $BASE/threads/101?api-version=7.1 --headers Content-Type=application/json --body @FILE" \
  "$FIX/resolve-answer.json"

mkdir -p "$DIR"
printf '{"provider":"azure","number":7,"state":"open","author":"mate","head_sha":"%s","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}\n' \
  "$HEAD" >"$DIR/PR.json"
cp "$FIX/threads-feed.json" "$DIR/threads.json"
cp "$FIX/findings.json" "$DIR/findings.json"

run_review ready acme/app "$PR" --json
assert_exit "ready stays advisory" 0
assert_envelope "ready envelope"
assert_json_field "the open pull request reads OPEN" OPEN '.data.state'
assert_json_field "a clean merge reads MERGEABLE" MERGEABLE '.data.mergeable'
assert_json_field "the approved build and the head's status both count" 2 '.data.ci.total'
assert_json_field "a review-style policy is not CI, so nothing fails" 0 '.data.ci.failing'
assert_json_field "the one inline thread is open" 1 '.data.threads_open'
assert_json_field "the open thread blocks" threads-open '.data.blockers[0].kind'
hoststub_argv_log az "$EVAL_SANDBOX/ready-argvs.txt"
assert_file_nogrep "no argv carries the token" "$EVAL_SANDBOX/ready-argvs.txt" "eval-secret-pat" -F

hoststub_assert_all_routed
: >"$HOSTSTUB_LOG"
rm -f "$DIR/.ready.err"
run_review pr-wait acme/app "$PR" --provider azure --until checks-green --timeout 5s --json
assert_exit "checks-green is met by the head's own checks" 0
assert_json_field "typed condition result" condition-met '.data.outcome'
assert_json_field "the snapshot names the head in full" "$HEAD" '.data.snapshot.head'
if [ -e "$DIR/.ready.err" ]; then bad "azure pr-wait staged a probe file"; else good "azure pr-wait writes no local file"; fi

hoststub_assert_all_routed
: >"$HOSTSTUB_LOG"
run_review threads resolve acme/app "$PR" --json
assert_exit "real resolve" 0
assert_envelope "real resolve envelope"
assert_json_field "resolve closes the self-authored addressed thread" 101 '.data.resolved[0]'
hoststub_argv_log az "$EVAL_SANDBOX/argv.log"
assert_file_eq "the self read and the one write are the literal argvs" \
  "$FIX/expected-resolve-argvs.txt" "$EVAL_SANDBOX/argv.log"
assert_file_nogrep "no argv carries the token" "$EVAL_SANDBOX/argv.log" "eval-secret-pat" -F
sed -n 's/^body-az //p' "$HOSTSTUB_LOG" >"$EVAL_SANDBOX/bodies.log"
assert_file_eq "the one write body is {status: fixed} in an owner-only file" \
  "$FIX/expected-resolve-bodies.txt" "$EVAL_SANDBOX/bodies.log"

hoststub_assert_all_routed
eval_end

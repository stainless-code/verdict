#!/usr/bin/env bash
#
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

STUB_SAVED="$EVAL_SANDBOX/gh-stub-orig"
cp "$EVAL_STUBBIN/gh" "$STUB_SAVED"
restore_stub() { cp "$STUB_SAVED" "$EVAL_STUBBIN/gh"; }
trap restore_stub EXIT
cat > "$EVAL_STUBBIN/gh" <<'EOF'
#!/usr/bin/env bash
echo "stub-gh $*" >> "${EVAL_STUBLOG:-/dev/null}"
if [ "${1:-}" = "api" ] && [ "${2:-}" = "graphql" ]; then
  mode="$(cat "${EVAL_SANDBOX:-/tmp}/recheck-mode" 2>/dev/null || echo unreachable)"
  case "$mode" in
    clear) printf '%s' '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}'; exit 0;;
    open) printf '%s' '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":false},{"isResolved":true}]}}}}}'; exit 0;;
    *) echo "evals-stub-gh: threads unreachable" >&2; exit 1;;
  esac
fi
echo "evals-stub-gh: network disabled ($*)" >&2
exit 1
EOF
chmod +x "$EVAL_STUBBIN/gh"

graphql_since() {
  local n
  n=$(tail -n +"$(( $1 + 1 ))" "$EVAL_STUBLOG" 2>/dev/null | grep -c "graphql" || true)
  printf '%s' "$n"
}
mark() { wc -l <"$EVAL_STUBLOG" | tr -d ' '; }
set_mode() { printf '%s' "$1" > "$EVAL_SANDBOX/recheck-mode"; }

HEAD_A="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
HEAD_D="dddddddddddddddddddddddddddddddddddddddd"

# live_mk_post stores the publication receipt a completed post leaves: the head
# it published at plus the evidence receipt its merge computed, so the always-on
# evidence dimension grades a recorded review instead of an absent receipt.
live_mk_post() {
  local pr="$1" head="$2"
  jq -n --arg h "$head" --argjson e "$(eval_evidence_receipt "$EVAL_SANDBOX/.verdict/state/$pr" "$head")" \
    '{schema_version:"1",review:{id:99},head:$h,posted_at:"2026-01-01T00:00:00Z",confidence:null,security_summary:null,evidence:$e}' \
    > "$EVAL_SANDBOX/.verdict/state/$pr/post.json"
}

CRIT_FINDING='[{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,"anchored":true,"body":"Critical boundary bug here.","suggestion":null,"inBounds":true,"rigor":"walked","severity":"critical","sig":"cccccccccccccccccccccccccccccccccccccccc","sig_version":"1","firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}]'

PR=4371
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
set_mode unreachable
before_hash="$(shasum "$EVAL_SANDBOX/.verdict/state/$PR/findings.json" "$EVAL_SANDBOX/.verdict/state/$PR/post.json" | shasum | cut -d' ' -f1)"
m="$(mark)"
run_review gate acme/app "$PR" --max-severity critical --require-head --live strict --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ]; then
  good "strict unreachable on a clean bundle exits 1 (never 3)"
else
  bad "strict unreachable clean exits $EVAL_STATUS, want 1"
fi
assert_file_grep "fail-closed line is typed" "$EVAL_ERR" "^gate: live_threads *unknown"
assert_file_grep "fail-closed line names the posture" "$EVAL_ERR" "offline posture is strict"
if jq -e '.next | contains("--live skip")' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "fail-closed next action names the recovery"
else
  bad "fail-closed next: $(jq -c '.next' <"$EVAL_OUT" 2>/dev/null)"
fi
assert_stream_nogrep "fail-closed line carries no live verdict" "$EVAL_ERR" "live open"
if grep -q "live thread recheck unreachable" "$EVAL_ERR"; then
  good "strict unreachable still warns on stderr"
else
  bad "strict unreachable warn missing: $(head -c 200 "$EVAL_ERR")"
fi
if [ "$(graphql_since "$m")" -ge 1 ]; then
  good "strict still attempted the lookup before failing closed"
else
  bad "strict paid no lookup call before failing"
fi
after_hash="$(shasum "$EVAL_SANDBOX/.verdict/state/$PR/findings.json" "$EVAL_SANDBOX/.verdict/state/$PR/post.json" | shasum | cut -d' ' -f1)"
if [ "$before_hash" = "$after_hash" ]; then
  good "fail-closed gate mutates no store"
else
  bad "fail-closed gate moved store bytes"
fi
run_review gate acme/app "$PR" --max-severity critical --require-head --live strict --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ] \
  && jq -e '.error == null' <"$EVAL_OUT" >/dev/null 2>&1 \
  && jq -e '.warnings | join(" ") | contains("offline posture is strict")' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "strict --json keeps the success-shaped envelope with the posture in warnings[]"
else
  bad "strict --json exits $EVAL_STATUS: $(jq -c '{error:.error,warnings:.warnings}' <"$EVAL_OUT" 2>/dev/null)"
fi

PR=4372
eval_mk_bundle "$PR"
printf '%s' "$CRIT_FINDING" | eval_write_findings "$PR"
set_mode unreachable
run_review gate acme/app "$PR" --max-severity critical --live strict --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ]; then
  good "strict unreachable on a tier-dirty bundle exits 1"
else
  bad "strict unreachable dirty exits $EVAL_STATUS, want 1"
fi
if grep -qE "^gate: findings +fail" "$EVAL_ERR" \
  && grep -qE "^gate: live_threads +unknown" "$EVAL_ERR"; then
  good "tier fail line and live fail-closed line coexist"
else
  bad "strict dirty stderr: $(head -c 300 "$EVAL_ERR")"
fi

PR=4373
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
set_mode clear
run_review gate acme/app "$PR" --max-severity critical --require-head --live strict --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "strict with a reachable clear lookup exits 0"
else
  bad "strict reachable exits $EVAL_STATUS, want 0"
fi
if grep -q "0 live open" "$EVAL_ERR" && grep -qE "^gate: live_threads +pass" "$EVAL_ERR"; then
  good "strict prints the same live pass line as auto"
else
  bad "strict reachable stderr: $(head -c 300 "$EVAL_ERR")"
fi

PR=4374
mkdir -p "$EVAL_SANDBOX/.verdict/state/local-offlinec"
cat > "$EVAL_SANDBOX/.verdict/state/local-offlinec/source.json" <<EOF
{"schema_version":"1","kind":"range","repo":"acme/app","slug":"offlinec","base_ref":null,"head_ref":"v2","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_sha":"$HEAD_D","range":"v1..v2","dirty":false,"diff_sha256":"0","files":1,"additions":1,"deletions":1,"tool_version":"0.0.0-test","model":null,"created_at":"2026-01-01T00:00:00Z"}
EOF
printf '[]' > "$EVAL_SANDBOX/.verdict/state/local-offlinec/findings.json"
jq -n --arg h "$HEAD_D" --argjson e "$(eval_evidence_receipt "$EVAL_SANDBOX/.verdict/state/local-offlinec" "$HEAD_D")" \
  '{schema_version:"1",review:{id:7},head:$h,posted_at:"2026-01-01T00:00:00Z",confidence:null,security_summary:null,evidence:$e}' \
  > "$EVAL_SANDBOX/.verdict/state/local-offlinec/post.json"
set_mode unreachable
m="$(mark)"
run_review gate acme/app offlinec --max-severity critical --require-head --live strict --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "strict on a local bundle stays neutral (exit 0)"
else
  bad "strict local exits $EVAL_STATUS, want 0"
fi
assert_file_grep "local skip notes the structural skip on the human stream" "$EVAL_ERR" "^gate: live_threads *skip"
assert_stream_nogrep "local skip adds no structural warning" "$EVAL_ERR" "warn: live recheck skipped"
assert_stream_nogrep "local skip prints no fail-closed line" "$EVAL_ERR" "offline posture is strict"
assert_eq "local skip pays zero graphql calls" "0" "$(graphql_since "$m")"

PR=4375
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
set_mode open
m="$(mark)"
run_review gate acme/app "$PR" --max-severity critical --require-head --live skip --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "--live skip exits 0 where auto would fail on the extra live open"
else
  bad "--live skip exits $EVAL_STATUS, want 0"
fi
assert_file_grep "skip warns loudly" "$EVAL_ERR" "live recheck skipped (--live skip"
assert_file_grep "skip prints a neutral skipped dimension line" "$EVAL_ERR" "^gate: live_threads *skip"
assert_stream_nogrep "skip prints no live verdict" "$EVAL_ERR" "live open"
assert_eq "skip pays zero graphql calls" "0" "$(graphql_since "$m")"
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ]; then
  good "same bundle without --live skip still fails (the skip is opt-in only)"
else
  bad "auto on the open bundle exits $EVAL_STATUS, want 1"
fi

set_mode open
run_review gate acme/app "$PR" --max-severity critical --require-head --live skip --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ] \
  && jq -e '.error == null and (.warnings | map(select(startswith("coverage: ") | not))) == ["patch identity unavailable — completeness compares heads","live recheck skipped (--live skip requested — gating on local dimensions only)"]' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "skip --json keeps the success shape with the skip in warnings[]"
else
  bad "skip --json exits $EVAL_STATUS: $(jq -c '{error:.error,warnings:.warnings}' <"$EVAL_OUT" 2>/dev/null)"
fi

PR=4376
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
set_mode unreachable
run_review gate acme/app "$PR" --max-severity critical --require-head --live auto --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "explicit --live auto exits 0 on unreachable (fail-open, like default)"
else
  bad "explicit auto exits $EVAL_STATUS, want 0"
fi
assert_file_grep "explicit auto warns unreachable" "$EVAL_ERR" "live thread recheck unreachable"
assert_stream_nogrep "explicit auto prints no live verdict" "$EVAL_ERR" "live open"

run_review gate acme/app "$PR" --max-severity critical --live bogus --coverage warn --json
if [ "$EVAL_STATUS" -eq 2 ] && grep -q "unknown --live posture 'bogus'" "$EVAL_ERR"; then
  good "unknown --live value refuses typed with exit 2"
else
  bad "bogus --live exits $EVAL_STATUS: $(head -c 200 "$EVAL_ERR")"
fi

PR=4377
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
set_mode clear
m="$(mark)"
run_review report acme/app "$PR" --live strict
if [ "$EVAL_STATUS" -eq 2 ]; then
  good "--live is a gate posture, so report refuses it (usage exit 2)"
else
  bad "report --live exits $EVAL_STATUS, want 2"
fi
assert_file_grep "report --live is an unknown flag" "$EVAL_ERR" "unknown flag '--live' for report"
assert_eq "the refusal makes zero calls" "0" "$(graphql_since "$m")"
run_review gate acme/app "$PR" --live strict
assert_exit "gate takes --live only beside a dimension" 2
assert_file_grep "a bare --live is not a dimension" "$EVAL_ERR" "gate needs at least one dimension"
assert_eq "the usage refusal makes zero calls" "0" "$(graphql_since "$m")"

eval_end

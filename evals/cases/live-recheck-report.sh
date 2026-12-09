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
    one) printf '%s' '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":false}]}}}}}'; exit 0;;
    open) printf '%s' '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":false},{"isResolved":false},{"isResolved":true}]}}}}}'; exit 0;;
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
HEAD_C="cccccccccccccccccccccccccccccccccccccccc"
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

INFO_FINDING='[{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,"anchored":true,"body":"Nit: clarify this line.","suggestion":null,"inBounds":true,"rigor":"pointed","severity":"informational","sig":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","sig_version":"1","firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}]'
CRIT_FINDING='[{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,"anchored":true,"body":"Critical boundary bug here.","suggestion":null,"inBounds":true,"rigor":"walked","severity":"critical","sig":"cccccccccccccccccccccccccccccccccccccccc","sig_version":"1","firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}]'

PR=4284
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
set_mode clear
m="$(mark)"
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "clear gate exits 0"
else
  bad "clear gate exits $EVAL_STATUS, want 0"
fi
if grep -qE "^gate: findings +pass" "$EVAL_ERR" \
  && grep -qE "^gate: head +pass" "$EVAL_ERR" \
  && grep -q "0 live open" "$EVAL_ERR" \
  && grep -q "0 local open" "$EVAL_ERR"; then
  good "clear gate prints all three pass lines with both live counts"
else
  bad "clear stderr: $(head -c 300 "$EVAL_ERR")"
fi
if [ "$(graphql_since "$m")" -ge 1 ]; then
  good "gate run paid the live recheck call"
else
  bad "gate run made no live recheck call"
fi
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ] \
  && jq -e '.error == null and (.warnings | map(select(startswith("coverage: ") | not))) == ["patch identity unavailable — completeness compares heads"]' <"$EVAL_OUT" >/dev/null 2>&1 \
  && [ "$(jq -r '[keys_unsorted[]] | sort | join(" ")' <"$EVAL_OUT" 2>/dev/null)" = "at data error next pr repo schema_version verb warnings" ]; then
  good "clear --json keeps the envelope shape with null error and no warnings beyond the advisory coverage one"
else
  bad "clear --json exits $EVAL_STATUS: $(jq -c '{error:.error,warnings:.warnings}' <"$EVAL_OUT" 2>/dev/null)"
fi

PR=4285
eval_mk_bundle "$PR"
printf '%s' "$INFO_FINDING" | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
set_mode one
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "below-tier finding with matching live count exits 0"
else
  bad "whole-store leg exits $EVAL_STATUS, want 0"
fi
if grep -q "1 live open" "$EVAL_ERR" && grep -q "1 local open" "$EVAL_ERR"; then
  good "live line compares against the whole-store open count"
else
  bad "whole-store stderr: $(head -c 300 "$EVAL_ERR")"
fi

PR=4286
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
before_hash="$(shasum "$EVAL_SANDBOX/.verdict/state/$PR/findings.json" "$EVAL_SANDBOX/.verdict/state/$PR/post.json" | shasum | cut -d' ' -f1)"
set_mode open
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ]; then
  good "unknown-live exits 1"
else
  bad "unknown-live exits $EVAL_STATUS, want 1"
fi
if grep -qE "^gate: live_threads +fail" "$EVAL_ERR" \
  && grep -q "2 live open" "$EVAL_ERR" \
  && grep -q "0 local open" "$EVAL_ERR" \
  && jq -e '.next | contains("resolve or reply to the live threads")' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "fail line names both counts plus the resolve-the-threads recovery"
else
  bad "fail stderr: $(head -c 300 "$EVAL_ERR")"
fi
if grep -qE "^gate: findings +pass" "$EVAL_ERR" \
  && grep -qE "^gate: head +pass" "$EVAL_ERR"; then
  good "local dimensions still print their own pass lines"
else
  bad "local pass lines missing: $(head -c 300 "$EVAL_ERR")"
fi
after_hash="$(shasum "$EVAL_SANDBOX/.verdict/state/$PR/findings.json" "$EVAL_SANDBOX/.verdict/state/$PR/post.json" | shasum | cut -d' ' -f1)"
if [ "$before_hash" = "$after_hash" ]; then
  good "failed gate mutates no store (report never posts)"
else
  bad "failed gate moved store bytes"
fi
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ] && jq -e '.error == null' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "failed gate --json keeps the success-shaped envelope (exit carries the failure)"
else
  bad "failed gate --json exits $EVAL_STATUS: $(jq -c '.error' <"$EVAL_OUT" 2>/dev/null)"
fi
run_review gate acme/app "$PR" --max-severity critical --force
if [ "$EVAL_STATUS" -eq 2 ] && grep -q "unknown flag '--force'" "$EVAL_ERR"; then
  good "gate has no --force escape (usage exit 2)"
else
  bad "--force gave exit $EVAL_STATUS: $(head -c 200 "$EVAL_ERR")"
fi

PR=4287
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
set_mode unreachable
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "unreachable on a clean bundle stays exit 0 (never exit 3)"
else
  bad "unreachable clean exits $EVAL_STATUS, want 0"
fi
assert_file_grep "unreachable warns with the neutral reason" "$EVAL_ERR" "live thread recheck unreachable"
assert_stream_nogrep "unreachable prints no live check: line (neutral)" "$EVAL_ERR" "live open"
if jq -e '.warnings | join(" ") | contains("live thread recheck unreachable")' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "envelope warnings carry the unreachable reason"
else
  bad "envelope warnings miss the reason: $(jq -c '.warnings' <"$EVAL_OUT" 2>/dev/null)"
fi

PR=4288
eval_mk_bundle "$PR"
printf '%s' "$CRIT_FINDING" | eval_write_findings "$PR"
set_mode unreachable
run_review gate acme/app "$PR" --max-severity critical --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ]; then
  good "unreachable on a tier-dirty bundle still exits 1 on the tier"
else
  bad "unreachable dirty exits $EVAL_STATUS, want 1"
fi
assert_file_grep "tier fail line names the failing rung" "$EVAL_ERR" "^gate: findings *fail"
assert_file_grep "dirty bundle warns unreachable" "$EVAL_ERR" "live thread recheck unreachable"
assert_stream_nogrep "dirty bundle prints no live verdict" "$EVAL_ERR" "live open"
if jq -e '.warnings | join(" ") | contains("live thread recheck unreachable")' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "dirty envelope warnings carry the unreachable reason"
else
  bad "dirty envelope warnings: $(jq -c '.warnings' <"$EVAL_OUT" 2>/dev/null)"
fi

PR=4290
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
set_mode clear
m="$(mark)"
run_review report acme/app "$PR"
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "advisory report exits 0"
else
  bad "advisory report exits $EVAL_STATUS, want 0"
fi
assert_stream_nogrep "advisory report prints no check: line" "$EVAL_ERR" "check:"
assert_eq "advisory report makes zero recheck calls" "0" "$(graphql_since "$m")"
cp "$EVAL_OUT" "$EVAL_SANDBOX/live-g4-first.txt"
run_review report acme/app "$PR"
if cmp -s "$EVAL_OUT" "$EVAL_SANDBOX/live-g4-first.txt"; then
  good "advisory output reads deterministically across runs"
else
  bad "advisory output differs between runs"
fi
rm -f "$EVAL_SANDBOX/live-g4-first.txt"
m="$(mark)"
run_review report acme/app "$PR" --json
assert_exit "advisory --json success" 0
if jq -e '.warnings == []' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "advisory --json stays warn-free"
else
  bad "advisory --json warnings: $(jq -c '.warnings' <"$EVAL_OUT" 2>/dev/null)"
fi
assert_stream_nogrep "advisory --json prints no check: line" "$EVAL_ERR" "check:"
assert_eq "advisory --json makes zero recheck calls" "0" "$(graphql_since "$m")"

PR=4289
eval_mk_bundle "$PR"
cat > "$EVAL_SANDBOX/.verdict/state/$PR/PR.json" <<EOF
{"schema_version":"1","provider":"gitlab","number":$PR,"title":"t","body":"","base_ref":"main","head_ref":"feat","base_sha":"$HEAD_C","head_sha":"$HEAD_A","author":"mate","url":"https://gitlab.example/acme/app/-/merge_requests/$PR","state":"open","draft":false,"files":[],"additions":0,"deletions":0}
EOF
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
# A provider bundle reads its own host: keep glab network-dead so the read
# fails the way an offline operator sees it, with no real host call.
cat > "$EVAL_STUBBIN/glab" <<'EOF'
#!/usr/bin/env bash
echo "evals-stub-glab: network disabled" >&2
exit 1
EOF
chmod +x "$EVAL_STUBBIN/glab"
set_mode clear
m="$(mark)"
run_review gate acme/app "$PR" --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "provider bundle with reviewed HEAD exits 0 (an unread host stays fail-open)"
else
  bad "provider read exits $EVAL_STATUS, want 0"
fi
assert_file_grep "provider run reads its own host and carries its stderr" "$EVAL_ERR" \
  "live thread recheck unreachable (evals-stub-glab: network disabled"
assert_stream_nogrep "provider run prints no live open line" "$EVAL_ERR" "live open"
assert_eq "provider run makes zero GitHub recheck calls" "0" "$(graphql_since "$m")"
if jq -e '.warnings | join(" ") | contains("live thread recheck unreachable")' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "provider read failure rides the envelope warnings"
else
  bad "provider envelope warnings: $(jq -c '.warnings' <"$EVAL_OUT" 2>/dev/null)"
fi
live_mk_post "$PR" "$HEAD_C"
m="$(mark)"
run_review gate acme/app "$PR" --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ] \
  && grep -q "stale-head" "$EVAL_ERR" && [ "$(graphql_since "$m")" -eq 0 ]; then
  good "stale provider bundle still fails on the local dimension with zero GitHub calls"
else
  bad "stale provider exits $EVAL_STATUS with $(graphql_since "$m") call(s)"
fi

mkdir -p "$EVAL_SANDBOX/.verdict/state/local-liverep"
cat > "$EVAL_SANDBOX/.verdict/state/local-liverep/source.json" <<EOF
{"schema_version":"1","kind":"range","repo":"acme/app","slug":"liverep","base_ref":null,"head_ref":"v2","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_sha":"$HEAD_D","range":"v1..v2","dirty":false,"diff_sha256":"0","files":1,"additions":1,"deletions":1,"tool_version":"0.0.0-test","model":null,"created_at":"2026-01-01T00:00:00Z"}
EOF
printf '[]' > "$EVAL_SANDBOX/.verdict/state/local-liverep/findings.json"
jq -n --arg h "$HEAD_D" --argjson e "$(eval_evidence_receipt "$EVAL_SANDBOX/.verdict/state/local-liverep" "$HEAD_D")" \
  '{schema_version:"1",review:{id:7},head:$h,posted_at:"2026-01-01T00:00:00Z",confidence:null,security_summary:null,evidence:$e}' \
  > "$EVAL_SANDBOX/.verdict/state/local-liverep/post.json"
set_mode clear
m="$(mark)"
run_review gate acme/app liverep --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "local bundle with reviewed HEAD exits 0"
else
  bad "local skip exits $EVAL_STATUS, want 0"
fi
assert_file_grep "local run notes the skip on the human stream" "$EVAL_ERR" "^gate: live_threads *skip"
assert_stream_nogrep "local run adds no skip warning" "$EVAL_ERR" "warn: live recheck skipped"
assert_stream_nogrep "local run prints no fetch-local noise" "$EVAL_ERR" "fetch-local" "-i"
assert_stream_nogrep "local run prints no live open line" "$EVAL_ERR" "live open"
assert_eq "local run makes zero recheck calls" "0" "$(graphql_since "$m")"
printf '%s' "$CRIT_FINDING" > "$EVAL_SANDBOX/.verdict/state/local-liverep/findings.json"
m="$(mark)"
run_review gate acme/app liverep --max-severity critical --coverage warn --json
if [ "$EVAL_STATUS" -eq 1 ] \
  && grep -qE "^gate: findings +fail" "$EVAL_ERR" && [ "$(graphql_since "$m")" -eq 0 ]; then
  good "tier-dirty local bundle still fails on the local dimension with zero calls"
else
  bad "dirty local exits $EVAL_STATUS with $(graphql_since "$m") call(s)"
fi

PR=4291
eval_mk_bundle "$PR"
printf '[]' | eval_write_findings "$PR"
live_mk_post "$PR" "$HEAD_A"
cat > "$EVAL_STUBBIN/gh" <<'EOF'
#!/usr/bin/env bash
echo "stub-gh $*" >> "${EVAL_STUBLOG:-/dev/null}"
if [ "${1:-}" = "api" ] && [ "${2:-}" = "graphql" ]; then
  printf '%s' '{"message":"Bad credentials","documentation_url":"https://docs.github.com/rest","status":"401"}'
  echo "evals-stub-gh: Bad credentials (HTTP 401)" >&2
  exit 1
fi
echo "evals-stub-gh: network disabled ($*)" >&2
exit 1
EOF
chmod +x "$EVAL_STUBBIN/gh"
run_review gate acme/app "$PR" --max-severity critical --require-head --coverage warn --json
if [ "$EVAL_STATUS" -eq 0 ]; then
  good "stdout-error gh on a clean bundle stays exit 0 (neutral)"
else
  bad "stdout-error gh exits $EVAL_STATUS, want 0"
fi
assert_file_grep "stdout-error gh warns unreachable" "$EVAL_ERR" "live thread recheck unreachable"
assert_file_grep "warn carries gh's own stderr" "$EVAL_ERR" "evals-stub-gh: Bad credentials (HTTP 401)"
assert_stream_nogrep "warn has no downstream jq crash" "$EVAL_ERR" "jq: error"
if jq -e '.warnings | join(" ") | contains("evals-stub-gh: Bad credentials (HTTP 401)")' <"$EVAL_OUT" >/dev/null 2>&1 \
  && ! jq -e '.warnings | join(" ") | contains("jq: error")' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "envelope warnings match the clean human warn"
else
  bad "stdout-error gh envelope warnings: $(jq -c '.warnings' <"$EVAL_OUT" 2>/dev/null)"
fi

eval_end

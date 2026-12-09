#!/usr/bin/env bash
#
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

HEAD="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

STUB_SAVED="$EVAL_SANDBOX/gh-stub-orig"
cp "$EVAL_STUBBIN/gh" "$STUB_SAVED"
restore_stub() { cp "$STUB_SAVED" "$EVAL_STUBBIN/gh"; }
trap restore_stub EXIT
cat > "$EVAL_STUBBIN/gh" <<'EOF'
#!/usr/bin/env bash
# post pins its calls to the bundle's host: github.com here, and only it.
if [ "${1:-}" = api ] && [ "${2:-}" = --hostname ] && [ "${3:-}" = github.com ]; then set -- api "${@:4}"; fi
case " $* " in *" --hostname"*) echo "evals-stub-gh: call pinned to another host ($*)" >&2; exit 64;; esac
echo "stub-gh $*" >> "${EVAL_STUBLOG:-/dev/null}"
if [ "${1:-}" = "api" ] && [ "${2:-}" = "graphql" ]; then
  printf '%s' '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}'; exit 0
fi
case "$*" in
  'api repos/'*'/reviews --paginate'|'api repos/'*'/comments --paginate')
    part="${2#*/pulls/}"
    pr="${part%%/*}"
    file="${2##*/}"
    if [ "$file" = comments ]; then file=inline; fi
    snapshot=".verdict/state/$pr/$file.json"
    if [ -f "$snapshot" ]; then cat "$snapshot"; else echo '[]'; fi
    exit 0;;

  *reviews*)
    if [ -f "${EVAL_SANDBOX:-/tmp}/rate-budget" ]; then
      count="$(cat "${EVAL_SANDBOX:-/tmp}/rate-count" 2>/dev/null || echo 0)"
      budget="$(cat "${EVAL_SANDBOX:-/tmp}/rate-budget")"
      printf '%s' "$(( count + 1 ))" > "${EVAL_SANDBOX:-/tmp}/rate-count"
      if [ "$count" -lt "$budget" ]; then
        echo "HTTP 429: You have exceeded a secondary rate limit. retry-after: 0, slow down" >&2
        exit 1
      fi
    fi
    if [ -n "${EVAL_SAVE_PAYLOAD:-}" ]; then cat >> "$EVAL_SAVE_PAYLOAD"; fi
    printf '%s' '{"id":101,"state":"commented","html_url":"https://example.invalid/r/101","submitted_at":"2026-01-01T00:00:00Z"}'
    exit 0;;
  *pulls*)
    printf 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'; exit 0;;
  *user*)
    printf 'someone-else'; exit 0;;
esac
echo "evals-stub-gh: network disabled ($*)" >&2
exit 1
EOF
chmod +x "$EVAL_STUBBIN/gh"

reviews_posts_since() {
  local n
  n=$(tail -n +"$(( $1 + 1 ))" "$EVAL_STUBLOG" 2>/dev/null | grep -c "reviews.*--method POST" || true)
  printf '%s' "$n"
}
mark() { wc -l <"$EVAL_STUBLOG" | tr -d ' '; }

mk_comment() { # $1 = pr — clean bundle carrying a non-binding review
  eval_mk_bundle "$1"
  eval_write_review "$1" <<'EOF'
{"schema_version":"1","body":"> ✅ Looks good — minor note below.","approved":false,"comments":[]}
EOF
}

PR=4471
mk_comment "$PR"
printf '%s' '1' > "$EVAL_SANDBOX/rate-budget"
rm -f "$EVAL_SANDBOX/rate-count"
m="$(mark)"
run_review post acme/app "$PR" --json
event="$(jq -r '.data.event // empty' <"$EVAL_OUT" 2>/dev/null || true)"
if [ "$EVAL_STATUS" -eq 0 ] && [ "$event" = "COMMENT" ] \
  && [ "$(reviews_posts_since "$m")" -eq 2 ]; then
  good "one 429 retries and posts exactly once (exit 0, two attempts)"
else
  bad "rate retry gave exit $EVAL_STATUS event '$event' calls $(reviews_posts_since "$m"), want 0/COMMENT/2"
fi
if grep -q "transient GitHub error — retry 1/2" "$EVAL_ERR"; then
  good "retry warns naming the attempt"
else
  bad "retry stderr: $(head -c 200 "$EVAL_ERR")"
fi
if [ "$(jq -r '.head // empty' "$EVAL_SANDBOX/.verdict/state/$PR/post.json" 2>/dev/null)" = "$HEAD" ]; then
  good "retried post records the reviewed SHA"
else
  bad "retried post wrote no post.json"
fi
rm -f "$EVAL_SANDBOX/rate-budget" "$EVAL_SANDBOX/rate-count"

PR=4472
mk_comment "$PR"
printf '%s' '99' > "$EVAL_SANDBOX/rate-budget"
rm -f "$EVAL_SANDBOX/rate-count"
m="$(mark)"
run_review post acme/app "$PR" --json
code="$(jq -r '.error.code // empty' <"$EVAL_OUT" 2>/dev/null || true)"
if [ "$EVAL_STATUS" -eq 1 ] && [ "$code" = "post-failed" ] \
  && [ "$(reviews_posts_since "$m")" -eq 3 ]; then
  good "persistent 429 fails after three attempts (exit 1, post-failed)"
else
  bad "persistent 429 gave exit $EVAL_STATUS code '$code' calls $(reviews_posts_since "$m"), want 1/post-failed/3"
fi
if [ ! -e "$EVAL_SANDBOX/.verdict/state/$PR/post.json" ] \
  && [ -z "$(ls "$EVAL_SANDBOX/.verdict/state/$PR"/.posted_* 2>/dev/null || true)" ]; then
  good "bounded failure arms nothing (no post.json, no marker)"
else
  bad "bounded failure armed the record"
fi
retry_at="$(jq -r '.error.retry_at // empty' <"$EVAL_OUT" 2>/dev/null || true)"
if [ -n "$retry_at" ] && jq -en --arg t "$retry_at" '$t | fromdateiso8601' >/dev/null 2>&1; then
  good "persistent 429 carries retry_at"
else
  bad "persistent 429 retry_at '$retry_at', want RFC 3339"
fi
rm -f "$EVAL_SANDBOX/rate-budget" "$EVAL_SANDBOX/rate-count"

PR=4473
eval_mk_bundle "$PR"
python3 -c "print('{\"schema_version\":\"1\",\"findings\":[{\"path\":\"notes.txt\",\"line\":2,\"claim\":\"' + 'x' * 70000 + '\",\"quote\":\"new line\",\"severity\":\"important\",\"confidence\":\"high\"}]}')" \
  | eval_write_review "$PR"
export EVAL_SAVE_PAYLOAD="$EVAL_SANDBOX/posted-4473.json"
rm -f "$EVAL_SAVE_PAYLOAD"
m="$(mark)"
run_review post acme/app "$PR" --json
unset EVAL_SAVE_PAYLOAD
event="$(jq -r '.data.event // empty' <"$EVAL_OUT" 2>/dev/null || true)"
if [ "$EVAL_STATUS" -eq 0 ] && [ "$event" = "COMMENT" ] \
  && [ "$(reviews_posts_since "$m")" -eq 3 ]; then
  good "oversized body posts twice as COMMENT + follow-up (exit 0)"
else
  bad "oversized body gave exit $EVAL_STATUS event '$event' calls $(reviews_posts_since "$m"), want 0/COMMENT/2"
fi
if grep -q "split into 3 review comments" "$EVAL_ERR" \
  && grep -q "posted follow-up" "$EVAL_ERR"; then
  good "split warns loudly and reports the landed follow-up"
else
  bad "split stderr: $(head -c 200 "$EVAL_ERR")"
fi
if jq -s -e '
  length == 3
  and (.[0].event == "COMMENT" and .[1].event == "COMMENT" and .[2].event == "COMMENT")
  and (.[2].comments | length == 0)
  and ((.[0].body | length) <= 65536 and (.[1].body | length) <= 65536 and (.[2].body | length) <= 65536)
  and (.[0].body | contains("continues in 2 follow-up"))
  and (.[2].body | contains("review body continued (part 3/3"))
  and (.[0].body | contains("verdict-footer"))
' "$EVAL_SANDBOX/posted-4473.json" >/dev/null; then
  good "all parts fit the limit: first carries the footer, last the continuation header"
else
  bad "split payloads: $(head -c 300 "$EVAL_SANDBOX/posted-4473.json")"
fi

PR=4474
eval_mk_bundle "$PR"
eval_write_review "$PR" <<'EOF'
{"schema_version":"1","body":"> ✅ Looks good — minor note below.","approved":false,"comments":[{"path":"ghost/file.txt","line":1,"body":"stray note on a file outside the diff"}]}
EOF
export EVAL_SAVE_PAYLOAD="$EVAL_SANDBOX/posted-4474.json"
rm -f "$EVAL_SAVE_PAYLOAD"
m="$(mark)"
run_review post acme/app "$PR" --json
unset EVAL_SAVE_PAYLOAD
moved="$(jq -r '.data.anchors.moved // empty' <"$EVAL_OUT" 2>/dev/null || true)"
kept="$(jq -r '.data.anchors.kept // empty' <"$EVAL_OUT" 2>/dev/null || true)"
if [ "$EVAL_STATUS" -eq 0 ] && [ "$moved" = "1" ] && [ "$kept" = "0" ] \
  && [ "$(reviews_posts_since "$m")" -eq 1 ]; then
  good "unknown-path comment moves (kept=0 moved=1, one review posted)"
else
  bad "unknown-path gave exit $EVAL_STATUS kept '$kept' moved '$moved', want 0/0/1"
fi
if grep -q "moved to body: unknown path" "$EVAL_ERR" \
  && jq -e '.warnings | join("\n") | contains("moved to body: unknown path")' "$EVAL_OUT" >/dev/null; then
  good "move warns loudly (stderr + envelope)"
else
  bad "move warning: $(head -c 200 "$EVAL_ERR")"
fi
if jq -e '.body | contains("Unanchored observations") and contains("ghost/file.txt")' \
  "$EVAL_SANDBOX/posted-4474.json" >/dev/null \
  && jq -e '.comments | length == 0' "$EVAL_SANDBOX/posted-4474.json" >/dev/null \
  && jq -e '[.[] | select(.path == "ghost/file.txt" and .anchored == false)] | length == 1' \
  "$EVAL_SANDBOX/.verdict/state/$PR/findings.json" >/dev/null; then
  good "moved comment lands in the body section, never inline"
else
  bad "moved payload/findings: $(head -c 300 "$EVAL_SANDBOX/posted-4474.json")"
fi

eval_end

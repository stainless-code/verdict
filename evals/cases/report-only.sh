#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

PR=7401
DIR="$EVAL_SANDBOX/.verdict/state/$PR"
PROMPT="$EVAL_PROCEDURE/prompts/ci.md"

eval_mk_bundle "$PR"
if [ -f "$DIR/PR.json" ] && [ -f "$DIR/full.diff" ]; then
  good "produced PR bundle $PR"
else
  bail "produced PR bundle $PR is incomplete"
fi

COMMANDS="$(grep -o '`verdict \(record\|report\|post\) [^`]*`' "$PROMPT" | tr -d '`' || true)"
assert_eq "the prompt names the check, the record, and the render, in order" \
  "verdict record owner/repo N --dry-run
verdict record owner/repo N
verdict report owner/repo N --output .verdict/state/N/report.md" "$COMMANDS"

run_step() {
  local line
  line="$(printf '%s\n' "$COMMANDS" | sed -n "${1}p" | sed "s|owner/repo|acme/app|; s|state/N/|state/$PR/|; s| N\$| $PR|; s| N | $PR |")"
  # shellcheck disable=SC2086 # the prompt's command is words, none with spaces
  set -- ${line#verdict }
  run_review "$@" --json
}

review_with() {
  jq -n --arg quote "$1" '{schema_version: "1", summary: "One nit, nothing blocking.",
    findings: [{path: "notes.txt", line: 2, side: "RIGHT", claim: "Nit: rename this line.",
      quote: $quote, confidence: "high", severity: "informational", rigor: "walked"}],
    receipts: [{hunk: "notes.txt\tNEW\t1\t3", quote: "new line"}],
    coverage: [{file: "notes.txt", ranges: "all"}]}' >"$DIR/review.json"
}

GH_BEFORE="$(wc -l <"$EVAL_STUBLOG" | tr -d ' ')"

review_with "a line the diff does not carry"
run_step 1
assert_exit "the dry run of a misquoted review completes" 0
if jq -e '.warnings | any(test("quote does not match full.diff"))' <"$EVAL_OUT" >/dev/null; then
  good "the dry run names the quote that does not match"
else
  bad "the dry run did not check the quote: $(jq -c '.warnings' <"$EVAL_OUT")"
fi

review_with "new line"
run_step 1
assert_exit "the dry run of the fixed review passes" 0
if [ ! -e "$DIR/findings.json" ] && [ ! -e "$DIR/record.json" ]; then
  good "the dry run stored nothing"
else
  bad "the dry run wrote a store"
fi

run_step 2
assert_exit "record stores a PR review" 0
assert_json_field "record says nothing was posted" \
  "report or triage the bundle; nothing was posted" '.next'
assert_eq "the receipt is bound to the fetched head" \
  "$(jq -r '.headRefOid' "$DIR/PR.json")" "$(jq -r '.head' "$DIR/record.json")"
assert_eq "the receipt carries the coverage attestation" "1" \
  "$(jq -r '[.coverage // empty] | length' "$DIR/record.json")"

run_step 3
assert_exit "report renders the recorded review" 0
assert_file_grep "the report carries the finding" "$DIR/report.md" "Nit: rename this line."

if [ ! -e "$DIR/post.json" ]; then
  good "no post receipt"
else
  bad "a report-only review wrote post.json"
fi
assert_eq "record and report made no host call" "$GH_BEFORE" "$(wc -l <"$EVAL_STUBLOG" | tr -d ' ')"

run_review post acme/app "$PR" --dry-run --approve=false --json
assert_exit "a recorded review passes the post dry run" 0
review_with "new line"
jq '.summary = "Edited after the record."' "$DIR/review.json" >"$DIR/review.tmp"
mv "$DIR/review.tmp" "$DIR/review.json"
run_review post acme/app "$PR" --dry-run --approve=false --json
assert_exit "a review edited after the record does not post" 1
assert_refusal "edited after record" "record-stale"

jq '.headRefOid = "cccccccccccccccccccccccccccccccccccccccc"' "$DIR/PR.json" >"$DIR/PR.tmp"
mv "$DIR/PR.tmp" "$DIR/PR.json"
cp "$DIR/findings.json" "$EVAL_SANDBOX/findings.before"
run_review post acme/app "$PR" --dry-run --approve=false --json
assert_refusal "record behind the fetched head" "record-stale"
if cmp -s "$EVAL_SANDBOX/findings.before" "$DIR/findings.json"; then
  good "the refused post left the findings store as it was"
else
  bad "the refused post changed findings.json"
fi
run_step 2
assert_exit "record runs again on the moved head" 0
run_review post acme/app "$PR" --dry-run --approve=false --json
assert_exit "the re-recorded review passes the post dry run" 0

eval_end

#!/usr/bin/env bash
#
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

mkdir -p "$EVAL_SANDBOX/xdg-empty"
export XDG_CONFIG_HOME="$EVAL_SANDBOX/xdg-empty"
unset REVIEW_MAX_BYTES REVIEW_OUTPUT_FORMAT REVIEW_LAYOUT_COMPACT REVIEW_COLOR_MODE || true
unset REVIEW_PUBLISH_FOOTER REVIEW_PUBLISH_ATTRIBUTION REVIEW_PUBLISH_ATTRIBUTION_TEXT || true
unset REVIEW_PUBLISH_COPYRIGHT REVIEW_PUBLISH_LOGO REVIEW_PUBLISH_LOGO_URL REVIEW_PUBLISH_OVERVIEW || true
unset REVIEW_PUBLISH_DIAGRAMS_STRUCTURAL || true
unset REVIEW_BUDGET_USD REVIEW_MODEL || true

(
  cd "$EVAL_SANDBOX" || exit 99
  git init -q 2>/dev/null || true
  git config user.email "chunk-recipe@example.com"
  git config user.name "chunk recipe"
  if [ ! -f .gitignore ]; then
    cat > .gitignore <<'EOF'
.verdict/state/
stubbin/
fakebin/
*.log
eval-out.bin
eval-err.txt
case-results.txt
EOF
  fi
  for i in 1 2 3 4 5 6; do
    awk -v f="$i" 'BEGIN{for(j=0;j<1500;j++) printf "base line %06d file%d padding padding padding padding\n", j, f}' > "mrec-f$i.txt"
  done
  git add mrec-f1.txt mrec-f2.txt mrec-f3.txt mrec-f4.txt mrec-f5.txt mrec-f6.txt .gitignore
  git commit -qm mrec-base 2>/dev/null || true
  MREC_BASE="$(git rev-parse HEAD)"
  for i in 1 2; do
    awk -v f="$i" 'BEGIN{for(j=0;j<1500;j++) printf "changed line %06d file%d completely new words words words\n", j, f}' > "mrec-f$i.txt"
  done
  git add mrec-f1.txt mrec-f2.txt
  git commit -qm mrec-slice-a 2>/dev/null || true
  MREC_A="$(git rev-parse HEAD)"
  for i in 3 4; do
    awk -v f="$i" 'BEGIN{for(j=0;j<1500;j++) printf "changed line %06d file%d completely new words words words\n", j, f}' > "mrec-f$i.txt"
  done
  git add mrec-f3.txt mrec-f4.txt
  git commit -qm mrec-slice-b 2>/dev/null || true
  MREC_B="$(git rev-parse HEAD)"
  for i in 5 6; do
    awk -v f="$i" 'BEGIN{for(j=0;j<1500;j++) printf "changed line %06d file%d completely new words words words\n", j, f}' > "mrec-f$i.txt"
  done
  git add mrec-f5.txt mrec-f6.txt
  git commit -qm mrec-slice-c 2>/dev/null || true
  MREC_C="$(git rev-parse HEAD)"
  awk 'BEGIN{for(i=0;i<7500;i++) printf "base line %06d padding padding padding padding padding\n", i}' > mrec-huge.txt
  git add mrec-huge.txt
  git commit -qm mrec-huge-half 2>/dev/null || true
  MREC_H0="$(git rev-parse HEAD)"
  awk 'BEGIN{for(i=7500;i<15000;i++) printf "base line %06d padding padding padding padding padding\n", i}' >> mrec-huge.txt
  git add mrec-huge.txt
  git commit -qm mrec-huge-full 2>/dev/null || true
  MREC_H1="$(git rev-parse HEAD)"
  printf '%s %s %s %s %s %s\n' "$MREC_BASE" "$MREC_A" "$MREC_B" "$MREC_C" "$MREC_H0" "$MREC_H1" > .mrec-shas
)
read -r MREC_BASE MREC_A MREC_B MREC_C MREC_H0 MREC_H1 < "$EVAL_SANDBOX/.mrec-shas"
rm -f "$EVAL_SANDBOX/.mrec-shas"
FULL_DIFF_BYTES="$(cd "$EVAL_SANDBOX" && git diff "$MREC_BASE" "$MREC_C" -- mrec-f1.txt mrec-f2.txt mrec-f3.txt mrec-f4.txt mrec-f5.txt mrec-f6.txt | wc -c | tr -d ' ')"
if [ "$FULL_DIFF_BYTES" -le 512000 ]; then
  bad "fixture diff $FULL_DIFF_BYTES bytes is not over the 512000 cap"
fi

run_review fetch-local acme/app mrecopt --range "$MREC_BASE..$MREC_C"
assert_exit "opted-out multi-file over-cap refuses" 1
assert_file_grep "opted-out refusal names the cap" "$EVAL_ERR" "exceeds its cap 512000 bytes"
assert_file_grep "opted-out refusal carries the split hint" "$EVAL_ERR" "try: split the range"
assert_file_grep "opted-out refusal names --range" "$EVAL_ERR" "--range"
assert_file_grep "opted-out refusal names the paths filter" "$EVAL_ERR" "paths filter"
assert_stream_nogrep "opted-out refusal mentions no chunking" "$EVAL_ERR" "chunk" "-i"
if [ ! -d "$EVAL_SANDBOX/.verdict/state/local-mrecopt/chunks" ]; then
  good "opted-out refusal writes no chunks dir"
else
  bad "opted-out refusal left a chunks dir"
fi
run_review fetch-local acme/app mrecopt --range "$MREC_BASE..$MREC_C" --json
if [ "$EVAL_STATUS" -eq 1 ] \
  && [ "$(jq -r '.error.code' <"$EVAL_OUT")" = "diff-too-large" ] \
  && jq -e '.error.candidates | length > 0' <"$EVAL_OUT" >/dev/null 2>&1 \
  && jq -r '.error.message' <"$EVAL_OUT" | matches "try: split the range"; then
  good "--json refusal keeps code + candidates + the manual hint"
else
  bad "--json refusal exits $EVAL_STATUS"
fi

run_review fetch-local acme/app mreca --range "$MREC_BASE..$MREC_A"
if [ "$EVAL_STATUS" -eq 0 ] \
  && [ -s "$EVAL_SANDBOX/.verdict/state/local-mreca/full.diff" ] \
  && [ -s "$EVAL_SANDBOX/.verdict/state/local-mreca/toc.txt" ] \
  && [ -s "$EVAL_SANDBOX/.verdict/state/local-mreca/hunks.tsv" ]; then
  good "hand slice 1/3 (--range base..slice-a) completes with a full bundle"
else
  bad "hand slice 1/3 exits $EVAL_STATUS: $(head -c 200 "$EVAL_ERR")"
fi
run_review fetch-local acme/app mrecb --range "$MREC_A..$MREC_B"
if [ "$EVAL_STATUS" -eq 0 ] \
  && [ -s "$EVAL_SANDBOX/.verdict/state/local-mrecb/full.diff" ]; then
  good "hand slice 2/3 (--range slice-a..slice-b) completes"
else
  bad "hand slice 2/3 exits $EVAL_STATUS: $(head -c 200 "$EVAL_ERR")"
fi
run_review fetch-local acme/app mrecc --range "$MREC_B..$MREC_C"
if [ "$EVAL_STATUS" -eq 0 ] \
  && [ -s "$EVAL_SANDBOX/.verdict/state/local-mrecc/full.diff" ]; then
  good "hand slice 3/3 (--range slice-b..slice-c) completes"
else
  bad "hand slice 3/3 exits $EVAL_STATUS: $(head -c 200 "$EVAL_ERR")"
fi
if [ "$(( $(wc -c <"$EVAL_SANDBOX/.verdict/state/local-mreca/full.diff" | tr -d ' ') + $(wc -c <"$EVAL_SANDBOX/.verdict/state/local-mrecb/full.diff" | tr -d ' ') + $(wc -c <"$EVAL_SANDBOX/.verdict/state/local-mrecc/full.diff" | tr -d ' ') ))" = "$FULL_DIFF_BYTES" ]; then
  good "hand slices partition the refused input (slice bytes sum to the full diff)"
else
  bad "hand-slice sizes do not sum to the refused diff"
fi
run_review fetch-local acme/app mrecpath --range "$MREC_BASE..$MREC_C" -- mrec-f1.txt mrec-f2.txt
if [ "$EVAL_STATUS" -eq 0 ] \
  && [ -s "$EVAL_SANDBOX/.verdict/state/local-mrecpath/full.diff" ] \
  && [ "$(wc -c <"$EVAL_SANDBOX/.verdict/state/local-mrecpath/full.diff" | tr -d ' ')" -le 512000 ]; then
  good "paths-narrowed re-fetch of the refused range completes under the cap"
else
  bad "paths-narrowed re-fetch exits $EVAL_STATUS: $(head -c 200 "$EVAL_ERR")"
fi

(
  cd "$EVAL_SANDBOX" || exit 99
  # One line over the cap: the single-file input that cannot be sliced.
  awk 'BEGIN{for(i=0;i<15000;i++) printf "changed %06d padding padding padding padding ", i; print ""}' > mrec-huge-1file.txt
  git add mrec-huge-1file.txt
  git commit -qm mrec-1file-full 2>/dev/null || true
  git rev-parse HEAD > .mrec-1f
  git rev-parse 'HEAD^' > .mrec-1f-base
)
MREC_1F="$(cat "$EVAL_SANDBOX/.mrec-1f")"
MREC_1F_BASE="$(cat "$EVAL_SANDBOX/.mrec-1f-base")"
rm -f "$EVAL_SANDBOX/.mrec-1f" "$EVAL_SANDBOX/.mrec-1f-base"
run_review fetch-local acme/app mrecdegen --chunk --range "$MREC_1F_BASE..$MREC_1F" -- mrec-huge-1file.txt
if [ "$EVAL_STATUS" -eq 1 ] \
  && grep -q "single file over cap" "$EVAL_ERR" \
  && grep -q "exceeds its cap 512000 bytes" "$EVAL_ERR" \
  && grep -q "try: split the range" "$EVAL_ERR"; then
  good "degenerate: single over-cap file with --chunk keeps the advisory refusal naming the manual path"
else
  bad "degenerate refusal exits $EVAL_STATUS: $(head -c 300 "$EVAL_ERR")"
fi
if [ ! -d "$EVAL_SANDBOX/.verdict/state/local-mrecdegen/chunks" ] \
  && [ ! -f "$EVAL_SANDBOX/.verdict/state/local-mrecdegen/chunks/manifest.json" ]; then
  good "degenerate refusal writes no chunks dir and no manifest (no half-write)"
else
  bad "degenerate refusal left chunk output behind"
fi

run_review fetch-local acme/app mrecdeghalf --range "$MREC_H0..$MREC_H1" -- mrec-huge.txt
if [ "$EVAL_STATUS" -eq 0 ] \
  && [ -s "$EVAL_SANDBOX/.verdict/state/local-mrecdeghalf/full.diff" ] \
  && [ "$(wc -c <"$EVAL_SANDBOX/.verdict/state/local-mrecdeghalf/full.diff" | tr -d ' ')" -le 512000 ]; then
  good "range-half-split re-fetch of the single huge file completes under the cap"
else
  bad "range-half-split exits $EVAL_STATUS: $(head -c 200 "$EVAL_ERR")"
fi

if grep -q "## Over-cap diffs" "$EVAL_ROOT/docs/manual.md" \
  && grep -q "chunks/manifest.json" "$EVAL_ROOT/docs/manual.md" \
  && grep -q -- "--chunk" "$EVAL_ROOT/docs/manual.md" \
  && grep -q "split the range" "$EVAL_ROOT/docs/manual.md" \
  && grep -q '"chunks"' "$EVAL_ROOT/docs/manual.md"; then
  good "operator manual presents the chunked path (knob, manifest, attestation) and the manual recipe"
else
  bad "operator manual misses the chunking/manual-recipe prose"
fi
if "$EVAL_CLI" --help 2>/dev/null | matches -- "--chunk"; then
  good "usage text names the --chunk opt-in"
else
  bad "usage text misses --chunk"
fi

rm -rf "$EVAL_SANDBOX/xdg-empty"
unset XDG_CONFIG_HOME || true

eval_end

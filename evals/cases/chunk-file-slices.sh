#!/usr/bin/env bash
#
# One file over the 512000-byte cap: the refusal offers slicing, a chunked
# fetch cuts the file into line ranges, and a finding in the second slice
# posts at the file's own line.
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

PR=4655
HEADA="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
BASEB="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
DIR="$EVAL_SANDBOX/.verdict/state/$PR"
row() { printf 'row %06d padding padding padding padding padding padding' "$1"; }
(
  cd "$EVAL_SANDBOX" || exit 99
  git init -q 2>/dev/null || true
  git config user.email "slices@example.com"
  git config user.name "slices"
)
# One added file is one hunk, so the cut has to fall between its lines.
{
  printf 'diff --git a/table.txt b/table.txt\nnew file mode 100644\nindex 0000000..1111111\n'
  printf -- '--- /dev/null\n+++ b/table.txt\n@@ -0,0 +1,12000 @@\n'
  awk 'BEGIN{for(i=1;i<=12000;i++) printf "+row %06d padding padding padding padding padding padding\n", i}'
} >"$EVAL_SANDBOX/slices-canned.diff"
BYTES="$(wc -c <"$EVAL_SANDBOX/slices-canned.diff" | tr -d ' ')"
[ "$BYTES" -gt 512000 ] || bad "fixture diff $BYTES bytes is not over the cap"
jq -n --arg h "$HEADA" --arg b "$BASEB" \
  '{state:"OPEN",headRefOid:$h,baseRefOid:$b,author:{login:"teammate"},files:[{path:"table.txt"}],
    url:"https://github.com/acme/app/pull/4655"}' >"$EVAL_SANDBOX/slices-pr.json"

STUB_SAVED="$EVAL_SANDBOX/gh-stub-orig"
cp "$EVAL_STUBBIN/gh" "$STUB_SAVED"
restore_stub() { cp "$STUB_SAVED" "$EVAL_STUBBIN/gh"; }
trap restore_stub EXIT
cat >"$EVAL_STUBBIN/gh" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = api ] && [ "\${2:-}" = --hostname ] && [ "\${3:-}" = github.com ]; then set -- api "\${@:4}"; fi
echo "stub-gh \$*" >> "\${EVAL_STUBLOG:-/dev/null}"
case "\$*" in
  'pr view'*) cat "$EVAL_SANDBOX/slices-pr.json"; exit 0;;
  'pr diff'*) cat "$EVAL_SANDBOX/slices-canned.diff"; exit 0;;
  *'--method POST'*reviews*|*reviews*'--method POST'*)
    cat > "$EVAL_SANDBOX/slices-payload.json"
    printf '%s' '{"id":101,"state":"commented","html_url":"https://example.invalid/r/101","submitted_at":"2026-01-01T00:00:00Z"}'
    exit 0;;
  'api repos/'*'/pulls/4655') printf '$HEADA'; exit 0;;
  *'pulls/4655 '*) printf '$HEADA'; exit 0;;
  'api user'*) printf 'someone-else'; exit 0;;
  'api repos/acme/app/pulls/4655/comments --paginate') echo '[]'; exit 0;;
  'api repos/acme/app/pulls/4655/reviews --paginate') echo '[]'; exit 0;;
  'api graphql -F owner=acme -F name=app -F pr=4655 -f query='*) echo '[]'; exit 0;;
esac
echo "evals-stub-gh: network disabled (\$*)" >&2
exit 1
EOF
chmod +x "$EVAL_STUBBIN/gh"

run_review fetch acme/app "$PR" --json
assert_exit "an over-cap single file refuses without the opt-in" 1
assert_json_field "the refusal stays diff-too-large" "diff-too-large" '.error.code'
assert_json_field "the first candidate offers the slice" "slice table.txt" \
  '.error.candidates[0] | "\(.kind) \(.files[0])"'
run_review fetch acme/app "$PR"
assert_file_grep "the next line leads with the slice" "$EVAL_ERR" \
  'next: re-run fetch or fetch-local with --chunk to review table.txt as line-range slices' "-F"
assert_file_grep "the hint offers chunking" "$EVAL_ERR" 'try: re-fetch with chunking on' "-F"

run_review fetch acme/app "$PR" --chunk --json
assert_exit "--chunk reviews the single file" 0
assert_json_field "the summary names the sliced file" "2 table.txt" '.data.chunk | "\(.count) \(.sliced_files[0])"'
MAN="$DIR/chunks/manifest.json"
B="$(jq -r '.chunks[0].slices[0].new_lines.end' "$MAN" 2>/dev/null || echo 0)"
assert_json_field "slice 2 starts on the line after slice 1 and ends the file" "$((B + 1)) 12000" \
  '.chunks[1].slices[0].new_lines | "\(.start) \(.end)"' "$MAN"
assert_file_grep "slice 2 carries its real line number in the hunk header" "$DIR/chunks/chunk-02.diff" \
  "@@ -0,0 +$((B + 1)),$((12000 - B)) @@" "-F"
assert_file_grep "toc.txt lists slice 2" "$DIR/toc.txt" \
  "- chunk-02: table.txt slice 2/2, new lines $((B + 1))-12000" "-F"
for name in chunk-01 chunk-02; do
  size="$(wc -c <"$DIR/chunks/$name.diff" | tr -d ' ')"
  if [ "$size" -le 512000 ]; then good "$name stays at or under the cap"; else bad "$name is $size bytes"; fi
done

TAIL=11000
jq -n --arg tail "$(row $TAIL)" --arg edge "$(row $((B + 1)))" \
  --argjson tl "$TAIL" --argjson from "$B" \
  '{schema_version:"1",chunks:["chunk-01"],findings:[
    {path:"table.txt",line:$tl,severity:"informational",confidence:"high",claim:"A note inside the second slice.",quote:$tail},
    {path:"table.txt",start_line:$from,line:($from+1),severity:"informational",confidence:"high",claim:"A note spanning the cut.",quote:$edge}]}' \
  >"$DIR/review.json"
run_review post acme/app "$PR" --json
assert_json_field "attesting slice 1 alone refuses" "missing-chunk-coverage" '.error.code'

jq '.chunks = ["chunk-01","chunk-02"]' "$DIR/review.json" >"$DIR/review.json.tmp"
mv "$DIR/review.json.tmp" "$DIR/review.json"
run_review post acme/app "$PR" --json
assert_exit "both slices attested posts" 0
assert_stream_nogrep "sliced chunks are not reported as drift" "$EVAL_OUT" "drifted"
assert_json_field "the slice-2 finding posts at the file's own line" "table.txt $TAIL" \
  "[.comments[] | select(.line == $TAIL)][0] | \"\\(.path) \\(.line)\"" "$EVAL_SANDBOX/slices-payload.json"
assert_json_field "a finding spanning the cut stays inline" "$B $((B + 1))" \
  '[.comments[] | select(.start_line != null)][0] | "\(.start_line) \(.line)"' "$EVAL_SANDBOX/slices-payload.json"

rm -rf "$EVAL_SANDBOX/xdg-empty"
rm -f "$EVAL_SANDBOX"/slices-canned.diff "$EVAL_SANDBOX"/slices-pr.json "$EVAL_SANDBOX"/slices-payload.json
unset XDG_CONFIG_HOME || true

eval_end

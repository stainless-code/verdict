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
  git config user.email "chunk-manifest@example.com"
  git config user.name "chunk manifest"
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
    awk -v f="$i" 'BEGIN{for(j=0;j<1500;j++) printf "base line %06d file%d padding padding padding padding\n", j, f}' > "cman-f$i.txt"
  done
  git add cman-f1.txt cman-f2.txt cman-f3.txt cman-f4.txt cman-f5.txt cman-f6.txt .gitignore
  git commit -qm cman-base 2>/dev/null || true
)
(
  cd "$EVAL_SANDBOX" || exit 99
  for i in 1 2 3 4 5 6; do
    awk -v f="$i" 'BEGIN{for(j=0;j<1500;j++) printf "changed line %06d file%d completely new words words words\n", j, f}' > "cman-f$i.txt"
  done
)
CMAN_FILES="cman-f1.txt cman-f2.txt cman-f3.txt cman-f4.txt cman-f5.txt cman-f6.txt"
# shellcheck disable=SC2086 # CMAN_FILES is a validated space-separated path list
set -- $CMAN_FILES
BUNDLE="$EVAL_SANDBOX/.verdict/state/local-cmanfix"
FULL_DIFF_BYTES="$(cd "$EVAL_SANDBOX" && git diff HEAD -- "$@" | wc -c | tr -d ' ')"
if [ "$FULL_DIFF_BYTES" -le 512000 ]; then
  bad "fixture diff $FULL_DIFF_BYTES bytes is not over the 512000 cap"
fi

# shellcheck disable=SC2086 # CMAN_FILES is a validated space-separated path list
run_review fetch-local acme/app cmanfix -- $CMAN_FILES
assert_exit "absent-knob multi-file over-cap refuses" 1
assert_file_grep "absent knob names the cap" "$EVAL_ERR" "exceeds its cap 512000 bytes"
assert_file_grep "absent knob carries the split hint" "$EVAL_ERR" "try: split the range"
assert_stream_nogrep "absent knob mentions no chunking" "$EVAL_ERR" "chunk" "-i"
if [ ! -d "$BUNDLE/chunks" ]; then
  good "absent refusal writes no chunks dir"
else
  bad "absent refusal left a chunks dir"
fi

# shellcheck disable=SC2086 # CMAN_FILES is a validated space-separated path list
run_review fetch-local acme/app cmanfix --chunk -- $CMAN_FILES
if [ "$EVAL_STATUS" -eq 0 ] \
  && grep -q "chunking opted in for group" "$EVAL_ERR" \
  && grep -q "chunked: .* chunk(s) at or under 512000 bytes" "$EVAL_ERR"; then
  good "--chunk succeeds with the opt-in + chunked notices"
else
  bad "--chunk exits $EVAL_STATUS: $(head -c 300 "$EVAL_ERR")"
fi
MAN="$BUNDLE/chunks/manifest.json"
if [ -f "$MAN" ] \
  && [ "$(jq -r '.schema_version' <"$MAN" 2>/dev/null)" = "1" ] \
  && [ "$(jq -r '.cap.bytes' <"$MAN" 2>/dev/null)" = "512000" ] \
  && [ "$(jq -r '.cap.source' <"$MAN" 2>/dev/null)" = "per-group: built-in defaults" ] \
  && [ "$(jq -r '.total_bytes' <"$MAN" 2>/dev/null)" = "$FULL_DIFF_BYTES" ] \
  && [ "$(jq -r '.total_bytes' <"$MAN" 2>/dev/null)" = "$(wc -c <"$BUNDLE/full.diff" | tr -d ' ')" ]; then
  good "manifest carries schema 1, cap 512000 + null source, total bytes matching full.diff"
else
  bad "manifest header: $(jq -c '{schema_version,cap,total_bytes}' <"$MAN" 2>/dev/null || echo MISSING)"
fi
N="$(jq -r '.chunk_count' <"$MAN" 2>/dev/null || echo 0)"
if [ "$N" -ge 2 ] 2>/dev/null \
  && [ "$(jq -r '.chunks | length' <"$MAN" 2>/dev/null)" = "$N" ]; then
  good "manifest lists $N chunks (ordered, more than one)"
else
  bad "chunk_count is '$N'"
fi
over=0
i=1
while [ "$i" -le "$N" ]; do
  name="$(printf 'chunk-%02d' "$i")"
  sz="$(wc -c <"$BUNDLE/chunks/$name.diff" 2>/dev/null | tr -d ' ' || echo 999999999)"
  case "$sz" in ''|*[!0-9]*) sz=999999999;; esac
  if [ "$sz" -gt 512000 ]; then over=$((over + 1)); fi
  if [ ! -s "$BUNDLE/chunks/$name.toc.txt" ] || [ ! -s "$BUNDLE/chunks/$name.roles.txt" ]; then
    bad "$name misses its checklist or roles file"
  fi
  if [ "$(jq -r ".chunks[$((i - 1))].bytes" <"$MAN" 2>/dev/null)" != "$sz" ]; then
    bad "$name manifest bytes mismatch on-disk size"
  fi
  i=$((i + 1))
done
if [ "$over" -eq 0 ]; then
  good "every chunk diff stays at or under the cap"
else
  bad "$over chunk(s) exceed the cap"
fi
if [ "$(jq -r '[.chunks[].files[]] | join(" ")' <"$MAN" 2>/dev/null)" = "$CMAN_FILES" ]; then
  good "manifest file lists partition the diff in order"
else
  bad "manifest files: $(jq -r '[.chunks[].files[]] | join(" ")' <"$MAN" 2>/dev/null)"
fi
rm -f "$EVAL_SANDBOX/cman-concat.diff"
: > "$EVAL_SANDBOX/cman-concat.diff"
i=1
while [ "$i" -le "$N" ]; do
  name="$(printf 'chunk-%02d' "$i")"
  cat "$BUNDLE/chunks/$name.diff" >> "$EVAL_SANDBOX/cman-concat.diff"
  i=$((i + 1))
done
if cmp -s "$EVAL_SANDBOX/cman-concat.diff" "$BUNDLE/full.diff"; then
  good "ordered chunk diffs concatenate byte-identically to full.diff"
else
  bad "chunk concat differs from full.diff"
fi
# Every chunk payload lists its sections in the order its manifest entry names
# them: chunk membership follows the semantic file order (package, then
# implementation and test stem), so the payload is the checklist, not the diff's
# own order. Each section is carried byte-identically; chunk-coverage grades the
# hunks and chunk-envelope the fenced assembly.
order_bad=0
while IFS= read -r cname; do
  [ -n "$cname" ] || continue
  payload="$(grep '^diff --git ' "$BUNDLE/chunks/$cname.diff" 2>/dev/null \
    | sed -E 's|^diff --git a/(.*) b/.*$|\1|' | paste -sd' ' - || true)"
  listed="$(jq -r --arg n "$cname" '.chunks[] | select(.name == $n) | .files | join(" ")' <"$MAN" 2>/dev/null)"
  if [ "$payload" != "$listed" ]; then
    order_bad=$((order_bad + 1))
  fi
done < <(jq -r '.chunks[].name' <"$MAN" 2>/dev/null)
if [ "$order_bad" -eq 0 ]; then
  good "each chunk diff carries its manifest files in manifest order"
else
  bad "$order_bad chunk(s) list their files differently from the manifest"
fi
if [ "$(cd "$EVAL_SANDBOX" && git diff --name-only HEAD -- $CMAN_FILES | LC_ALL=C sort | tr '\n' ' ')" = "$(jq -r '[.chunks[].files[]] | sort | join(" ") | . + " "' <"$MAN" 2>/dev/null)" ]; then
  good "every diff file appears in exactly one chunk"
else
  bad "chunk coverage differs from the diff file set"
fi
if [ -f "$BUNDLE/full.diff" ] && [ -f "$BUNDLE/toc.txt" ] && [ -f "$BUNDLE/roles.txt" ] \
  && [ "$(jq -r '.head_sha' <"$MAN" 2>/dev/null)" = "null" ] \
  && [ "$(jq -r '.base_sha' <"$MAN" 2>/dev/null)" = "$(jq -r '.base_sha' <"$BUNDLE/source.json" 2>/dev/null)" ] \
  && [ -n "$(jq -r '.base_sha' <"$MAN" 2>/dev/null)" ] \
  && [ "$(jq -r '.base_sha' <"$MAN" 2>/dev/null)" != "null" ]; then
  good "top-level bundle keeps the full diff; manifest SHAs match source.json (dirty worktree head reads null)"
else
  bad "bundle SHAs: manifest $(jq -c '{head_sha,base_sha}' <"$MAN" 2>/dev/null)"
fi
missing_refs=0
i=1
while [ "$i" -le "$N" ]; do
  idx=$((i - 1))
  for key in diff toc roles; do
    ref="$(jq -r ".chunks[$idx].$key" <"$MAN" 2>/dev/null)"
    if [ ! -s "$EVAL_SANDBOX/$ref" ]; then missing_refs=$((missing_refs + 1)); fi
  done
  i=$((i + 1))
done
if [ "$missing_refs" -eq 0 ]; then
  good "every manifest coverage reference resolves to a non-empty file"
else
  bad "$missing_refs manifest reference(s) missing on disk"
fi

cp "$MAN" "$EVAL_SANDBOX/cman-manifest-1.json"
i=1
while [ "$i" -le "$N" ]; do
  name="$(printf 'chunk-%02d' "$i")"
  cp "$BUNDLE/chunks/$name.diff" "$EVAL_SANDBOX/cman-$name-1.diff"
  i=$((i + 1))
done
# shellcheck disable=SC2086 # CMAN_FILES is a validated space-separated path list
run_review fetch-local acme/app cmanfix --chunk -- $CMAN_FILES
if [ "$EVAL_STATUS" -eq 0 ] && cmp -s "$EVAL_SANDBOX/cman-manifest-1.json" "$MAN"; then
  good "re-fetch reproduces the identical manifest"
else
  bad "re-fetch exits $EVAL_STATUS / manifest differs"
fi
same=0
i=1
while [ "$i" -le "$N" ]; do
  name="$(printf 'chunk-%02d' "$i")"
  if cmp -s "$EVAL_SANDBOX/cman-$name-1.diff" "$BUNDLE/chunks/$name.diff"; then
    same=$((same + 1))
  fi
  i=$((i + 1))
done
if [ "$same" -eq "$N" ]; then
  good "re-fetch reproduces every chunk diff byte-identically"
else
  bad "re-fetch chunk diffs differ ($same/$N same)"
fi

# shellcheck disable=SC2086 # CMAN_FILES is a validated space-separated path list
run_review fetch-local acme/app cmanfix --chunk --json -- $CMAN_FILES
if [ "$EVAL_STATUS" -eq 0 ] \
  && [ "$(jq -r '.data.chunk.count' <"$EVAL_OUT" 2>/dev/null)" = "$N" ] \
  && [ "$(jq -r '.data.chunk.manifest' <"$EVAL_OUT" 2>/dev/null)" = ".verdict/state/local-cmanfix/chunks/manifest.json" ] \
  && [ "$(jq -r '.data.chunk.total_bytes' <"$EVAL_OUT" 2>/dev/null)" = "$FULL_DIFF_BYTES" ]; then
  good "--json carries the additive data.chunk summary"
else
  bad "--json chunk summary: $(jq -c '.data.chunk // "absent"' <"$EVAL_OUT" 2>/dev/null)"
fi
if [ "$(jq -r '[keys_unsorted[]] | sort | join(" ")' <"$EVAL_OUT" 2>/dev/null)" = "at data error next pr repo schema_version verb warnings" ] \
  && jq -e '.error == null' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "--json keeps the envelope keys with chunk added under data"
else
  bad "--json envelope shape broke: $(jq -r '[keys_unsorted[]] | sort | join(" ")' <"$EVAL_OUT" 2>/dev/null)"
fi

(cd "$EVAL_SANDBOX" && git diff HEAD -- $CMAN_FILES > "$EVAL_SANDBOX/cman-canned.diff")

(
  cd "$EVAL_SANDBOX" || exit 99
  git checkout -q -- $CMAN_FILES
  # One line over the cap: the single-file input that cannot be sliced.
  awk 'BEGIN{for(i=0;i<16000;i++) printf "base %06d padding padding padding padding ", i; print ""}' > cman-huge.txt
  git add cman-huge.txt
  git commit -qm cman-huge-base 2>/dev/null || true
  awk 'BEGIN{for(i=0;i<16000;i++) printf "changed %06d padding padding padding padding ", i; print ""}' > cman-huge.txt
)
run_review fetch-local acme/app cmanhuge --chunk -- cman-huge.txt
if [ "$EVAL_STATUS" -eq 1 ] \
  && grep -q "chunking opted in for group" "$EVAL_ERR" \
  && grep -q "single file over cap" "$EVAL_ERR" \
  && grep -q "exceeds its cap 512000 bytes" "$EVAL_ERR" \
  && grep -q "try: split the range" "$EVAL_ERR"; then
  good "single over-cap file keeps the advisory refusal with the opted-in notice"
else
  bad "single-file fallback exits $EVAL_STATUS: $(head -c 300 "$EVAL_ERR")"
fi
if [ ! -d "$EVAL_SANDBOX/.verdict/state/local-cmanhuge/chunks" ] \
  && [ ! -f "$EVAL_SANDBOX/.verdict/state/local-cmanhuge/chunks/manifest.json" ]; then
  good "fallback writes no chunks dir and no manifest (no half-write)"
else
  bad "fallback left chunk output behind"
fi
run_review fetch-local acme/app cmanhuge --chunk --json -- cman-huge.txt
if [ "$EVAL_STATUS" -eq 1 ] \
  && [ "$(jq -r '.error.code' <"$EVAL_OUT")" = "diff-too-large" ] \
  && jq -e '.error.candidates | length > 0' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "fallback --json keeps code + candidates"
else
  bad "fallback --json exits $EVAL_STATUS"
fi
if [ ! -d "$EVAL_SANDBOX/.verdict/state/local-cmanhuge/chunks" ]; then
  good "fallback --json writes no chunks dir either"
else
  bad "fallback --json left a chunks dir"
fi

CMAN_FAKEBIN="$EVAL_SANDBOX/fakebin"
mkdir -p "$CMAN_FAKEBIN"
jq -n --argjson files "$(printf '%s\n' $CMAN_FILES | jq -R . | jq -s 'map({path:.})')" \
  '{state:"OPEN",headRefOid:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",baseRefOid:"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",author:{login:"teammate"},files:$files}' \
  > "$EVAL_SANDBOX/cman-pr.json"
cat > "$CMAN_FAKEBIN/gh" <<'EOF'
#!/usr/bin/env bash
echo "fake-gh $*" >> "${EVAL_STUBLOG:-/dev/null}"
if [ "$1" = "pr" ] && [ "$2" = "view" ]; then cat "$EVAL_SANDBOX/cman-pr.json"; exit 0; fi
if [ "$1" = "pr" ] && [ "$2" = "diff" ]; then cat "$EVAL_SANDBOX/cman-canned.diff"; exit 0; fi
if [ "$1" = "api" ]; then echo "[]"; exit 0; fi
echo "fake-gh: unexpected call ($*)" >&2; exit 1
EOF
chmod +x "$CMAN_FAKEBIN/gh"
run_review_fake() {
  eval_seed_base
  set +e
  (
    cd "$EVAL_SANDBOX" || exit 99
    PATH="$CMAN_FAKEBIN:$EVAL_STUBBIN:$PATH" "$EVAL_CLI" "$@" \
      >"$EVAL_OUT" 2>"$EVAL_ERR"
  )
  EVAL_STATUS=$?
  set -e
  return 0
}
run_review_fake fetch acme/app 4399 --chunk
if [ "$EVAL_STATUS" -eq 0 ] \
  && grep -q "chunked: .* chunk(s) at or under 512000 bytes" "$EVAL_ERR" \
  && [ -f "$EVAL_SANDBOX/.verdict/state/4399/chunks/manifest.json" ]; then
  good "PR fetch --chunk succeeds with chunks + manifest"
else
  bad "PR fetch --chunk exits $EVAL_STATUS: $(head -c 300 "$EVAL_ERR")"
fi
if [ "$(jq -r '.head_sha' <"$EVAL_SANDBOX/.verdict/state/4399/chunks/manifest.json" 2>/dev/null)" = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" ] \
  && [ "$(jq -r '.base_sha' <"$EVAL_SANDBOX/.verdict/state/4399/chunks/manifest.json" 2>/dev/null)" = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" ] \
  && [ "$(jq -r '.total_bytes' <"$EVAL_SANDBOX/.verdict/state/4399/chunks/manifest.json" 2>/dev/null)" = "$FULL_DIFF_BYTES" ]; then
  good "PR manifest records the PR head/base SHAs and total bytes"
else
  bad "PR manifest: $(jq -c '{head_sha,base_sha,total_bytes}' <"$EVAL_SANDBOX/.verdict/state/4399/chunks/manifest.json" 2>/dev/null)"
fi
pr_concat_bytes=0
pr_over=0
for f in "$EVAL_SANDBOX"/.verdict/state/4399/chunks/chunk-*.diff; do
  sz="$(wc -c <"$f" | tr -d ' ')"
  pr_concat_bytes=$((pr_concat_bytes + sz))
  if [ "$sz" -gt 512000 ]; then pr_over=$((pr_over + 1)); fi
done
if [ "$pr_over" -eq 0 ] && [ "$pr_concat_bytes" = "$FULL_DIFF_BYTES" ]; then
  good "PR chunks each stay under the cap and sum to the full diff"
else
  bad "PR chunks: $pr_over over cap, $pr_concat_bytes bytes vs $FULL_DIFF_BYTES"
fi
run_review_fake fetch acme/app 4399 --chunk --json
if [ "$EVAL_STATUS" -eq 0 ] \
  && jq -e '.data.chunk.count >= 2' <"$EVAL_OUT" >/dev/null 2>&1 \
  && jq -e '.error == null' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "PR --json carries the additive chunk summary with a null error"
else
  bad "PR --json exits $EVAL_STATUS: $(jq -c '.data.chunk // "absent"' <"$EVAL_OUT" 2>/dev/null)"
fi

(
  cd "$EVAL_SANDBOX" || exit 99
  git checkout -q -- cman-f1.txt cman-f2.txt cman-f3.txt cman-f4.txt cman-f5.txt cman-f6.txt cman-huge.txt 2>/dev/null || true
)
rm -rf "$CMAN_FAKEBIN" "$EVAL_SANDBOX/xdg-empty"
rm -f "$EVAL_SANDBOX"/cman-concat.diff "$EVAL_SANDBOX"/cman-manifest-1.json "$EVAL_SANDBOX"/cman-chunk-*.diff
rm -f "$EVAL_SANDBOX"/cman-canned.diff "$EVAL_SANDBOX"/cman-pr.json
unset XDG_CONFIG_HOME || true

eval_end

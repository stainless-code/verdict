#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

BIN="$EVAL_SANDBOX/bin"
export CLAUDE_CONFIG_DIR="$EVAL_SANDBOX/claude-state"
export SAYS="$EVAL_SANDBOX/says.json"
mkdir -p "$BIN" "$CLAUDE_CONFIG_DIR"
ln -s "$EVAL_CLI" "$BIN/verdict"
export PATH="$BIN:$EVAL_STUBBIN:$PATH"

# Both reviewers say what $SAYS holds, and each confirms what the other found.
cat >"$BIN/claude" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
directive="${!#}"
case "$directive" in
  *"Check only incoming candidates."*)
    request="${directive#*request }"
    request="${request%%. Candidate*}"
    artifact="${directive#*Write only }"
    artifact="${artifact%%. Work in*}"
    jq '{results: [.candidates[] | {sig: .sig, verdict: "confirmed", evidence: "The call decides whether the caller breaks.",
      quote: {path: .finding.path, side: "RIGHT", line: .finding.line, text: .finding.quote}}]}' "$request" >"$artifact"
    exit 0 ;;
esac
rest="${directive#*Write }"
artifact="${rest%% FIRST with \{*}"
bundle="$(dirname "$artifact")"
bundle="${bundle%/x-finder-*}"
mkdir -p "$(dirname "$artifact")"
receipts="$(awk -F'\t' '$2 == "NEW"' "$bundle/hunks.tsv" | while IFS= read -r hunk; do
  line="$(printf '%s' "$hunk" | cut -f3)"
  jq -n --arg hunk "$hunk" --arg quote "$(sed -n "${line}p" "$REPO/app.go")" '{hunk: $hunk, quote: $quote}'
done | jq -s .)"
jq --argjson receipts "$receipts" '{schema_version: "1", summary: "Read all of it.", findings: .findings, triage: (.triage // []),
  receipts: $receipts, coverage: [{file: "app.go", ranges: "all"}]}' "$SAYS" >"$artifact"
STUB
chmod +x "$BIN/claude"

v() {
  set +e
  (cd "$REPO" && verdict "$@" </dev/null >"$EVAL_OUT" 2>"$EVAL_ERR")
  # shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
  EVAL_STATUS=$?
  set -e
}

export REPO="$EVAL_SANDBOX/repo"
STORE="$REPO/.verdict/state/local-work/findings.json"
start() {
  rm -rf "$REPO"
  mkdir -p "$REPO"
  git -C "$REPO" init -q -b main
  git -C "$REPO" config user.email rule@example.com
  git -C "$REPO" config user.name 'rule eval'
  printf 'package app\n' >"$REPO/app.go"
  git -C "$REPO" add .
  git -C "$REPO" commit -qm base
}
code() { printf '%s\n' "$@" >"$REPO/app.go"; }

# at LINE SEVERITY: one finding, always in the same words.
at() {
  jq -nc --argjson line "$1" --arg severity "$2" --arg quote "$(sed -n "${1}p" "$REPO/app.go")" '{path: "app.go", line: $line,
    side: "RIGHT", claim: "The error of close is dropped.", quote: $quote, confidence: "high", severity: $severity, rigor: "walked"}'
}
review() { # label, then the findings
  local label="$1" finders="${FINDERS:-2}"
  shift
  printf '%s\n' "$@" | jq -s --argjson triage "${TRIAGE:-[]}" '{findings: ., triage: $triage}' >"$SAYS"
  v fetch-local acme/app work
  assert_exit "$label: fetch" 0
  v run acme/app local-work --agent claude --finders "$finders"
  assert_exit "$label: run" 0
  v record acme/app local-work
  assert_exit "$label: record" 0
}
gate() { # label exit
  v gate acme/app local-work --max-severity important --live skip
  assert_exit "$1: gate" "$2"
}
holds() { # label, then "line status severity" of every finding
  assert_eq "$1" "$2" "$(jq -r 'map("\(.line) \(.status) \(.severity)") | join(", ")' <(jq "sort_by(.line)" "$STORE"))"
}
decide() { # line status
  v triage acme/app local-work --sig "$(jq -r --argjson line "$1" '.[] | select(.line == $line).sig[0:12]' "$STORE")" \
    --status "$2" --rationale "Looked at the call by hand, and this is right."
  assert_exit "a person decides $2 on line $1" 0
}

BODY=('package app' '' 'func first() {' '	f.close()' '}' '' 'func second() {' '	f.close()' '}')

# The same words about two places are two findings, and each wants a decision.
start
code "${BODY[@]}"
review "two places" "$(at 4 important)" "$(at 8 important)"
holds "both stay" "4 open important, 8 open important"
assert_eq "both are confirmed by the other reviewer" "confirmed confirmed" \
  "$(jq -r 'map(.verification.cross.status) | join(" ")' "$STORE")"
decide 4 false-positive
assert_file_grep "triage says for which lines" "$EVAL_OUT" 'for the reviewed lines at app.go:4; a later record opens it again if they have changed by then' -F
gate "one of two decided" 1
assert_file_grep "the gate names the other" "$EVAL_OUT" '1 open finding(s) at-or-above important: app.go:8' -F
decide 8 wont-fix
gate "both decided" 0

# A decision about lines goes with them, and ends when they change.
TOP=('package app' 'import "a"' 'import "b"' 'import "c"')
FIRST=('func first() {' '	f.close()' '}')
BETWEEN=('var a' 'var b' 'var c')
SECOND=('func second() {' '	f.close()' '}')
start
code "${TOP[@]}" "${FIRST[@]}" "${BETWEEN[@]}" "${SECOND[@]}"
review "two places, further down" "$(at 6 important)" "$(at 12 important)"
decide 6 false-positive
decide 12 wont-fix
code "${TOP[0]}" '// new' "${TOP[@]:1}" "${FIRST[@]}" "${BETWEEN[@]}" "${SECOND[@]}"
review "moved" "$(at 7 important)"
holds "both decisions moved along" "7 false-positive important, 13 wont-fix important"
assert_file_grep "one is reported again, and record says so" "$EVAL_ERR" 'app.go:7 (' -F
gate "moved lines" 0
code "${TOP[0]}" '// new' "${TOP[@]:1}" "${FIRST[@]}" "${BETWEEN[@]}" "${SECOND[0]}" '	_ = f.close()' '}'
review "one of them changed"
holds "the changed one is open" "7 false-positive important, 13 open important"
gate "changed lines" 1

# Two lines that read the same, and an edit right beside one: the other side still
# says which is which. With both sides edited nothing does, and that decision does
# not count any more.
start
code "${TOP[@]}" "${FIRST[@]}" "${BETWEEN[@]}" "${SECOND[@]}"
review "beside" "$(at 6 important)" "$(at 12 important)"
decide 6 false-positive
decide 12 wont-fix
code "${TOP[@]}" 'func renamed() {' "${FIRST[@]:1}" "${BETWEEN[@]}" "${SECOND[@]}"
review "an edit beside one of them"
holds "the code below tells them apart" "6 false-positive important, 12 wont-fix important"
code "${TOP[@]}" 'func again() {' "${FIRST[1]}" '	return // now' "${FIRST[@]:2}" "${BETWEEN[@]}" "${SECOND[@]}" '// the end'
review "edits on both sides of one of them"
holds "only that one opens" "6 open important, 13 wont-fix important"

# Neither a milder word nor an agent's claim opens the gate.
for FINDERS in 2 1; do
  export FINDERS
  start
  code "${BODY[@]}"
  review "$FINDERS reviewers, first" "$(at 4 important)"
  review "$FINDERS reviewers, milder" "$(at 4 informational)"
  holds "$FINDERS reviewers: the higher severity stays" "4 open important"
  assert_file_grep "$FINDERS reviewers: record says so" "$EVAL_ERR" 'is reported again as informational. It stays important until a person decides' -F
  gate "$FINDERS reviewers, milder" 1
done
SIG="$(jq -r '.[0].sig' "$STORE")"
TRIAGE="$(jq -nc --arg sig "$SIG" '[{sig: $sig, status: "wont-fix", rationale: "The process ends right after this call."}]')"
review "an agent claims" "$(at 4 important)"
unset TRIAGE FINDERS
holds "an agent's claim closes nothing" "4 open important"
gate "an agent's claim" 1
v report acme/app local-work
assert_file_grep "report shows the proposal" "$EVAL_OUT" 'proposed as wont-fix by the reviewing agent, .*: The process ends right after this call\.' ""
assert_file_grep "report shows what settles it" "$EVAL_OUT" "settle it: verdict triage acme/app local-work --sig ${SIG:0:8} --status wont-fix" -F
decide 4 wont-fix
gate "a person settles it" 0

# A store in which an older version let the agent close it, before any record.
jq '.[0] |= (.triagedBy = "agent" | .history |= map(del(.state, .file)))' "$STORE" >"$STORE.new" && mv "$STORE.new" "$STORE"
gate "closed by an agent, an older version" 1

# A prefix that fits several names each of them.
jq '.[0].sig = "abcdef0123456789abcdef0123456789abcdef01" | . + [.[0] | .sig = "abcdef0199999999abcdef0123456789abcdef01" | .line = 8]' \
  "$STORE" >"$STORE.new" && mv "$STORE.new" "$STORE"
v triage acme/app local-work --sig abcdef01 --status wont-fix --rationale "Looked at the call by hand, and this is right."
assert_exit "an ambiguous prefix" 1
assert_file_grep "it says which ones there are and how to name them" "$EVAL_ERR" \
  'sig prefix abcdef01 fits several findings: app.go:4 is abcdef012, app.go:8 is abcdef019' -F

# A decision covers the severity it was made for and anything lower.
start
code "${BODY[@]}"
review "harmless at first" "$(at 4 informational)"
decide 4 wont-fix
review "as harmless" "$(at 4 informational)"
holds "the decision covers it" "4 wont-fix informational"
review "worse" "$(at 4 critical)"
holds "a higher severity opens it" "4 open critical"
assert_file_grep "record says why" "$EVAL_ERR" 'is open again (decided as informational, now critical). It was closed as wont-fix by a person' -F
gate "worse" 1

# An agent can call triage through MCP. That closes, and the gate names it.
jq -nc --arg sig "$(jq -r '.[0].sig' "$STORE")" '{jsonrpc: "2.0", id: 2, method: "tools/call", params: {name: "triage",
  arguments: {repo: "acme/app", pr: "local-work", sig: $sig, status: "wont-fix", rationale: "The process ends right after this call."}}}' |
  { echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}'; cat; } |
  (cd "$REPO" && verdict mcp) >"$EVAL_SANDBOX/mcp.out" 2>"$EVAL_SANDBOX/mcp.err"
gate "closed through MCP" 0
assert_file_grep "the gate names what an MCP call closed" "$EVAL_OUT" '; closed through MCP: app.go:4 (' -F
v report acme/app local-work
assert_file_grep "report says who closed it" "$EVAL_OUT" 'closed as wont-fix by a call through MCP, ' -F

# What a validation pass lowers is not in the way of the gate, which says so.
start
code "${BODY[@]}"
review "to be validated" "$(at 4 important)"
jq -nc --arg sig "$(jq -r '.[0].sig' "$STORE")" \
  '{schema_version: "1", head_sha: "dirty", results: [{sig: $sig, verdict: "DOWNGRADED", from_severity: "important",
    to_severity: "informational", reason: "Only a log line is lost."}]}' >"$REPO/.verdict/state/local-work/validation.json"
v record acme/app local-work
assert_exit "record with a validation pass" 0
gate "lowered" 0
assert_file_grep "the gate names what validation lowered" "$EVAL_OUT" '; lowered by validation: app.go:4 (' -F
v report acme/app local-work
assert_file_grep "report says from what" "$EVAL_OUT" 'lowered by validation, .*: important → informational: Only a log line is lost\.' ""

eval_end

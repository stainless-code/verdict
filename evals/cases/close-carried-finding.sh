#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

BIN="$EVAL_SANDBOX/bin"
export CLAUDE_CONFIG_DIR="$EVAL_SANDBOX/claude-state"
export HOST="$EVAL_SANDBOX/host"
mkdir -p "$BIN" "$CLAUDE_CONFIG_DIR" "$HOST"
ln -s "$EVAL_CLI" "$BIN/verdict"
export PATH="$BIN:$EVAL_STUBBIN:$PATH"

# The reviewer reports the line "bad line" and nothing else. BLIND=1 makes it
# miss even that: a second look that finds nothing proves nothing. CRASH=1 makes
# the second reviewer die, and CRASH=all both of them.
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
    jq --arg verdict "${CHECK_VERDICT:-confirmed}" '{results: [.candidates[] | {sig: .sig, verdict: $verdict,
      evidence: "The added line decides whether the caller breaks.",
      quote: {path: "notes.txt", side: "RIGHT", line: 2, text: "bad line"}}]}' "$request" >"$artifact"
    exit 0 ;;
esac
rest="${directive#*Write }"
artifact="${rest%% FIRST with \{*}"
bundle="$(dirname "$artifact")"
bundle="${bundle%/x-finder-*}"
line="$(grep -m1 '^+[a-z]* line' "$bundle/full.diff" | cut -c2-)"
case "${CRASH:-}:$artifact" in
  1:*finder-2* | all:*) exit 9 ;;
esac
findings='[]'
if [ "$line" = "bad line" ] && [ "${BLIND:-}" != 1 ]; then
  findings='[{"path":"notes.txt","line":2,"side":"RIGHT","claim":"Bug: this line breaks the caller.","quote":"bad line","confidence":"high","severity":"important","rigor":"walked"}]'
fi
hunk="$(awk -F'\t' '$2 == "NEW" { print; exit }' "$bundle/hunks.tsv")"
mkdir -p "$(dirname "$artifact")"
jq -n --argjson findings "$findings" --arg line "$line" --arg hunk "$hunk" '{schema_version: "1",
  summary: "Reviewed the one changed line.", findings: $findings, receipts: [{hunk: $hunk, quote: $line}],
  coverage: [{file: ($hunk | split("\t")[0]), ranges: "all"}]}' >"$artifact"
STUB

cat >"$BIN/gh" <<'STUB'
#!/usr/bin/env bash
if [ "${1:-}" = api ] && [ "${2:-}" = --hostname ] && [ "${3:-}" = github.com ]; then set -- api "${@:4}"; fi
base="$(cat "$HOST/base")"
head="$(cat "$HOST/head")"
case "$*" in
  "pr view 42 --repo acme/app --json "*)
    jq -n --arg base "$base" --arg head "$head" '{number: 42, title: "Change a line", state: "OPEN", isDraft: false,
      author: {login: "someone"}, body: "", baseRefName: "main", headRefName: "topic", baseRefOid: $base,
      headRefOid: $head, additions: 1, deletions: 1, changedFiles: 1,
      files: [{path: "notes.txt", additions: 1, deletions: 1}], labels: [], url: "https://github.com/acme/app/pull/42"}' ;;
  "pr diff 42 --repo acme/app"*) git -C "$HOST/repo" diff "$base" "$head" ;;
  "api repos/acme/app/compare/"*)
    range="$(printf '%s' "$*" | sed 's#^api repos/acme/app/compare/##; s# .*##; s#?.*##')"
    git -C "$HOST/repo" diff "${range%%...*}" "${range##*...}" ;;
  "api graphql "*)
    printf '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}' ;;
  "api repos/acme/app/pulls/42/reviews --paginate" | "api repos/acme/app/pulls/42/comments --paginate") printf '[]' ;;
  *)
    echo "gh stub: no answer registered for: $*" >&2
    echo "$*" >>"$HOST/unregistered.log"
    exit 64 ;;
esac
STUB
chmod +x "$BIN/claude" "$BIN/gh"
: >"$HOST/unregistered.log"

v() {
  set +e
  (cd "$REPO" && verdict "$@" </dev/null >"$EVAL_OUT" 2>"$EVAL_ERR")
  # shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
  EVAL_STATUS=$?
  set -e
}

# start FORM NAME: a repository whose first review will report one finding.
start() {
  FORM="$1"
  REPO="$EVAL_SANDBOX/$1-$2"
  mkdir -p "$REPO"
  git -C "$REPO" init -q -b main
  git -C "$REPO" config user.email carried@example.com
  git -C "$REPO" config user.name 'carried eval'
  printf 'one\nold line\nthree\n' >"$REPO/notes.txt"
  git -C "$REPO" add .
  git -C "$REPO" commit -qm base
  rm -f "$HOST/repo"
  ln -s "$REPO" "$HOST/repo"
  git -C "$REPO" rev-parse HEAD >"$HOST/base"
  if [ "$FORM" = pr ]; then SLUG=42; else SLUG=local-work; fi
  STORE="$REPO/.verdict/state/$SLUG/findings.json"
  since=""
  change 'one\nbad line\nthree\n'
}

# change TEXT: the author's next state, committed on a pull request.
change() {
  # shellcheck disable=SC2059 # the text is the format on purpose
  printf "$1" >"$REPO/notes.txt"
  [ "$FORM" = pr ] || return 0
  since="$(cat "$HOST/head" 2>/dev/null || true)"
  git -C "$REPO" commit -qam change
  git -C "$REPO" rev-parse HEAD >"$HOST/head"
}

fetched() {
  if [ "$FORM" = local ]; then
    v fetch-local acme/app work
  elif [ -f "$STORE" ]; then
    v fetch acme/app 42 --since "$since"
  else
    v fetch acme/app 42
  fi
  assert_exit "$FORM: $1: fetch" 0
}

review() { # label [run flags]
  local label="$1"
  shift
  fetched "$label"
  v run acme/app "$SLUG" --agent claude "$@"
  assert_exit "$FORM: $label: run" "${RUN_EXIT:-0}"
  v record acme/app "$SLUG"
  assert_exit "$FORM: $label: record" 0
}

gate() { # label exit findings-line
  v gate acme/app "$SLUG" --max-severity important --live skip
  assert_exit "$FORM: $1: gate" "$2"
  assert_eq "$FORM: $1: the findings line" "${3//SIG/$(jq -r '.[0].sig[0:8] // ""' "$STORE")}" "$(sed -n 's/^gate: findings  *//p' "$EVAL_OUT")"
}

close() {
  SIG="$(jq -r '.[0].sig[0:8]' "$STORE")"
  v triage acme/app "$SLUG" --sig "$SIG" --status addressed --rationale "Replaced the line and ran the caller by hand."
  assert_exit "$FORM: a person closes the finding" 0
  assert_file_grep "$FORM: triage says what opens it again" "$EVAL_OUT" \
    'triaged .* -> addressed — for notes.txt as it was reviewed. It opens again when that file is edited later, so close findings after the last push' ""
}

# no_yes LABEL: the gate stays shut, whatever its lines say.
no_yes() {
  v gate acme/app "$SLUG" --max-severity important --live skip
  assert_exit "$FORM: $1: gate" 1
}

HALF="unknown  the two-finder execution is incomplete (execution manifest is incomplete), so no finding is settled — unknown, never a pass"
CLEAN="pass  no open findings at-or-above important"
OPEN="fail  1 open finding(s) at-or-above important: notes.txt:2 (SIG)"

for form in local pr; do
  start "$form" fixed
  review "first round"
  gate "the finding stands" 1 "$OPEN"
  change 'one\ngood line\nthree\n'
  review "second round, nothing reported"
  gate "nobody closed it yet" 1 "$OPEN"
  assert_file_grep "$form: the advice names the finding and the command, and that a fix is not enough" "$EVAL_OUT" \
    "try: .*: fix, review the fix (fetch, run, record), then close it with verdict triage acme/app $SLUG --sig $(
      jq -r '.[0].sig[0:8]' "$STORE"
    ) --status addressed --rationale \"<why>\" (or --status false-positive when it is no real problem) — a fix alone closes nothing, then re-run gate" ""
  close
  gate "closed by a person" 0 "$CLEAN"
  v report acme/app "$SLUG"
  assert_file_grep "$form: the report explains the yes" "$EVAL_OUT" \
    'closed as addressed by a person, .*: Replaced the line and ran the caller by hand\.' ""
  v report acme/app "$SLUG" --json
  assert_json_field "$form: so does its JSON" "addressed human Replaced the line and ran the caller by hand." \
    '[.data | .. | objects | select(has("triagedBy")) | "\(.status) \(.triagedBy) \(.rationale)"] | join("|")'
  v record acme/app "$SLUG"
  gate "recorded once more on the same code" 0 "$CLEAN"
  change 'one\ngood line\nthree!\n'
  review "one byte later"
  assert_file_grep "$form: record says that it is open again" "$EVAL_ERR" \
    'is open again (notes.txt changed after this was closed). It was closed as addressed by a person' -F
  gate "one changed byte" 1 "$OPEN"

  start "$form" early
  review "first round"
  change 'one\ngood line\nthree\n'
  fetched "the fix"
  close
  v run acme/app "$SLUG" --agent claude
  v record acme/app "$SLUG"
  assert_file_grep "$form: a decision after a fetch is about the code reviewed before it" "$EVAL_ERR" \
    'is open again (notes.txt changed after this was closed). It was closed as addressed by a person' -F
  gate "closed between fetch and record" 1 "$OPEN"
  close
  gate "closed after that record" 0 "$CLEAN"

  start "$form" repeated
  review "first round"
  close
  v run acme/app "$SLUG" --agent claude
  v record acme/app "$SLUG"
  assert_file_grep "$form: record says that it is reported again" "$EVAL_ERR" \
    'is reported again, though it was closed as addressed by a person' -F
  gate "reported again on the same code" 0 \
    "$CLEAN; reported again after it was closed: notes.txt:2 ($SIG)"
  v report acme/app "$SLUG"
  assert_file_grep "$form: the report says so too" "$EVAL_OUT" 'reported again .*, after it was closed' ""

  # The control: nobody fixed it and nobody closed it.
  start "$form" ignored
  review "first round"
  export BLIND=1
  review "two reviewers miss it"
  gate "two reviewers miss it" 1 "$OPEN"
  review "one reviewer misses it" --finders 1
  gate "one reviewer misses it" 1 "$OPEN"
  v record acme/app "$SLUG"
  gate "recorded once more" 1 "$OPEN"
  unset BLIND

  start "$form" contested
  export CHECK_VERDICT=insufficient
  RUN_EXIT=1 review "first round, not confirmed"
  export BLIND=1
  review "second round, nothing reported"
  unset BLIND CHECK_VERDICT
  SIG="$(jq -r '.[0].sig[0:8]' "$STORE")"
  gate "open and never confirmed" 1 \
    "unknown  notes.txt:2 ($SIG) is still open, not confirmed by a second reviewer — unknown, never a pass"
  assert_file_grep "$form: advice that can help" "$EVAL_OUT" \
    'try: decide on the finding that no second reviewer confirmed: review again with verdict run and record, or close it with verdict triage' -F
  assert_file_nogrep "$form: no advice that cannot" "$EVAL_OUT" "review.json"

  # A yes needs a recorded review. A run that nobody recorded is none.
  start "$form" unrecorded
  export BLIND=1
  CRASH=1 RUN_EXIT=1 review "the second reviewer dies"
  gate "half a review" 1 "$HALF"
  v run acme/app "$SLUG" --agent claude --finders 1
  assert_exit "$form: one reviewer, not recorded: run" 0
  no_yes "one reviewer, not recorded"
  unset BLIND
  v run acme/app "$SLUG" --agent claude --finders 1
  no_yes "one reviewer with a finding, not recorded"
  CRASH=all v run acme/app "$SLUG" --agent claude --finders 1
  no_yes "one reviewer who dies, not recorded"
done

# What follows is about a checkout, which can change under a decision.
start local committed
review "first round"
change 'one\ngood line\nthree\n'
review "the fix"
close
git -C "$REPO" commit -qam fix
v fetch-local acme/app work --range HEAD~1..HEAD
assert_exit "the fix as a commit: fetch" 0
v run acme/app "$SLUG" --agent claude
v record acme/app "$SLUG"
gate "the same file, now committed" 0 "$CLEAN"

start local "base"
review "first round"
change 'one\nold line\nthree\n'
printf 'other line\n' >"$REPO/other.txt"
git -C "$REPO" add -N other.txt
review "the change is taken back"
close
gate "the file is as the base has it" 0 "$CLEAN"
change 'one\nnew line\nthree\n'
git -C "$REPO" commit -qm "someone else's change" notes.txt
review "the base has another file now"
gate "the base changed the file" 1 "$OPEN"

start local older
review "first round"
change 'one\ngood line\nthree\n'
review "the fix"
close
jq '.[0].history |= map(del(.state, .file, .file_sha256))' "$STORE" >"$STORE.new"
mv "$STORE.new" "$STORE"
v record acme/app "$SLUG"
assert_file_grep "a decision that names no code opens once" "$EVAL_ERR" \
  'is open again (closed by an older verdict, which did not note the code). It was closed as addressed by a person' -F
gate "closed by an older verdict" 1 "$OPEN"
close
v record acme/app "$SLUG"
gate "closed once more, now with the code" 0 "$CLEAN"

start local early
review "first round"
change 'one\ngood line\nthree\n'
close
assert_file_grep "closing before the review of the fix is told apart" "$EVAL_ERR" 'review the fix first, then close it' -F

assert_eq "every host call was one the case knows" "" "$(cat "$HOST/unregistered.log")"
eval_end

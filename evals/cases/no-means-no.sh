#!/usr/bin/env bash
# Every reason for a no, held against every verb that could say yes: with one
# and with two reviewers, after `record`, after `post` alone, and after both.
# The everyday reviews that must say yes are the controls: no issue, every point
# met, only a finding below the limit, and a dismissed finding.
# `ready --check` is the exception: it says whether a review may start.
# internal/archtest fails when a gate dimension, an evidence problem, a result for
# a point or a reason to withhold an approval has no row.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

ROOT="$(cd "$EVAL_SANDBOX" && pwd)"
BIN="$ROOT/bin"
export CLAUDE_CONFIG_DIR="$ROOT/claude-state"
mkdir -p "$BIN" "$CLAUDE_CONFIG_DIR/debug" "$ROOT/rows"

# The reviewer. $REASON picks what it reports about the one changed line.
cat >"$BIN/claude" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
directive="${!#}"
line='{"path":"notes.txt","side":"RIGHT","line":2,"text":"new line"}'
case "$directive" in
  *"Check only incoming candidates."*)
    request="${directive#*request }"; request="${request%%. Candidate*}"
    artifact="${directive#*Write only }"; artifact="${artifact%%. Work in*}"
    verdict=confirmed; [ "$REASON" != unconfirmed ] || verdict=refuted
    jq --arg v "$verdict" --argjson q "$line" '{results: [.candidates[] | {sig, verdict: $v, evidence: "The changed line shows it.", quote: $q}]}' "$request" >"$artifact"
    exit 0 ;;
esac
artifact="${directive#*Write }"; artifact="${artifact%% FIRST with \{*}"
second=""; case "$artifact" in *x-finder-2*) second=yes ;; esac
if [ "$REASON" = interrupted ] && [ -n "$second" ]; then exit 1; fi
status=met
case "$REASON" in
  violated | old-receipt) status=violated ;;
  unmet | lost-list | cleared-list) status=unmet ;;
  split) [ -n "$second" ] || status=violated ;;
esac
# Two points, one called violated and one unmet: by both reviewers, split between
# them, and by both beside a third that nobody judged.
both=no
case "$REASON" in mixed | mixed-unjudged | mixed-split) both=yes ;; esac
if [ "$REASON" = mixed-split ]; then
  if [ -n "$second" ]; then rows='["met","unmet"]'; else rows='["violated","met"]'; fi
else
  rows='["violated","unmet"]'
fi
jq -n --arg reason "$REASON" --arg status "$status" --arg both "$both" --argjson rows "$rows" '
  {schema_version: "1", summary: "Read.",
   findings: (if $reason | IN("unrated", "finding", "unconfirmed", "misquoted", "dismissed", "minor") then
     [{path: "notes.txt", line: 2, side: "RIGHT", severity: (if $reason == "minor" then "informational" else "important" end), confidence: "high", rigor: "walked",
       claim: "This line is wrong.", quote: (if $reason == "misquoted" then "another line" else "new line" end)}
      | if $reason == "unrated" then del(.severity) else . end] else [] end),
   spec_checks: (if $both == "yes" then [["The line is new", $rows[0]], ["The old line stays", $rows[1]]
     | {item: .[0], status: .[1]} + (if .[1] == "unmet" then {note: "Nothing does it."} else {evidence: {path: "notes.txt", line: 2, quote: "new line"}} end)]
     elif $reason | IN("no-issue", "ungraded") then [] else [{item: "The line is new", status: $status}
     + (if $status == "unmet" then {note: "Nothing does it."} else {evidence: {path: "notes.txt", line: 2, quote: "new line"}} end)] end),
   receipts: (if $reason == "unread" then [] else [{hunk: "notes.txt\tNEW\t1\t3", quote: "new line"}] end)}
   + (if $reason == "uncovered" then {} else {coverage: [{file: "notes.txt", ranges: "all"}]} end)' >"$artifact"
EOF

cat >"$BIN/gh" <<'EOF'
#!/usr/bin/env bash
if [ "${1:-}" = api ] && [ "${2:-}" = --hostname ] && [ "${3:-}" = github.com ]; then set -- api "${@:4}"; fi
head="$(git rev-parse HEAD)"
case "$*" in
  *graphql*) echo '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}' ;;
  "pr checks"*) echo '[]' ;;
  "pr view"*) printf '{"isDraft":false,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","body":"%060d","state":"OPEN","headRefOid":"%s"}\n' 0 "$head" ;;
  *--paginate*) echo '[]' ;;
  *reviews*) cat >sent.json; echo '{"id":101,"state":"commented","html_url":"https://example.invalid/r/101","submitted_at":"2026-01-01T00:00:00Z"}' ;;
  *pulls*) printf '%s' "$head" ;;
  *user*) printf 'someone-else' ;;
  *) echo "unregistered: $*" >&2; exit 64 ;;
esac
EOF
chmod +x "$BIN/claude" "$BIN/gh"
export PATH="$BIN:$EVAL_STUBBIN:$PATH"

# One reviewed pull request, before anything is recorded or posted.
reviewed() { # dir reason finders
  mkdir -p "$1" && cd "$1"
  git init -q -b main
  git config user.email no@example.com && git config user.name 'no means no'
  printf 'one\nold line\nthree\n' >notes.txt
  printf '# Goal\n\n- The line is new\n' >../"$(basename "$1").spec.md"
  git add . && git commit -qm initial
  git checkout -qb change
  printf 'one\nnew line\nthree\n' >notes.txt
  git commit -qam change
  case "$2" in mixed*) printf -- '- The old line stays\n' >>../"$(basename "$1").spec.md" ;; esac
  [ "$2" != mixed-unjudged ] || printf -- '- It is fast\n' >>../"$(basename "$1").spec.md"
  local spec=(--spec ../"$(basename "$1").spec.md")
  [ "$2" != no-issue ] || spec=()
  "$EVAL_CLI" fetch-local acme/app t --base main ${spec[@]+"${spec[@]}"}
  mv .verdict/state/local-t .verdict/state/7
  rm .verdict/state/7/source.json
  printf '{"state":"OPEN","headRefOid":"%s","baseRefOid":"%s","author":{"login":"teammate"},"url":"https://github.com/acme/app/pull/7"}\n' \
    "$(git rev-parse HEAD)" "$(git rev-parse main)" >.verdict/state/7/PR.json
  REASON="$2" "$EVAL_CLI" run acme/app 7 --agent claude --finders "$3" --rounds 1 && echo 0 >run.exit || echo $? >run.exit
  [ -f .verdict/state/7/review.json ]
}

verb() { "$EVAL_CLI" "$@" >out.txt 2>&1; }

row() { # reason finders: prints "<path> <verb> yes|no" lines
  local base="$ROOT/$1-$2" path sent
  (reviewed "$base" "$1" "$2") >"$base.log" 2>&1 || { echo "setup failed"; return 0; }
  for path in approve record post both; do
    cp -R "$base" "$base-$path" && cd "$base-$path"
    # A fetch without the issue takes the list of sources away, and the review of
    # the time when there was one stays.
    [ "$1" != lost-list ] || rm .verdict/state/7/context.json
    case "$path" in record | both) verb record acme/app 7 || true ;; esac
    case "$path" in post | both) verb post acme/app 7 || true ;; esac
    if [ "$1" = dismissed ] && [ "$path" != approve ]; then
      verb triage acme/app 7 --sig "$(jq -r '.[0].sig' .verdict/state/7/findings.json)" --status false-positive \
        --rationale "The caller already checks this value." || true
    fi
    [ "$1" != cleared-list ] || echo '[]' >.verdict/state/7/context.json
    if [ "$1" = old-receipt ]; then
      for file in .verdict/state/7/post.json .verdict/state/7/record.json; do
        [ ! -f "$file" ] || { jq 'del(.spec_checks)' "$file" >old.json && mv old.json "$file"; }
      done
    fi
    if [ "$1" = strange-result ]; then
      for file in .verdict/state/7/post.json .verdict/state/7/record.json; do
        [ ! -f "$file" ] || { jq '.spec_checks[0].status = "partly"' "$file" >new.json && mv new.json "$file"; }
      done
    fi
    if [ "$path" != approve ]; then
      if verb gate acme/app 7 --max-severity important --live skip; then echo "$path gate yes"; else echo "$path gate no"; fi
      if verb ready acme/app 7 && grep -q '^ready: yes' out.txt; then echo "$path ready yes"; else echo "$path ready no"; fi
      if verb ready acme/app 7 --check; then echo "$path ready--check yes"; else echo "$path ready--check no"; fi
    fi
    case "$path" in
      approve | record)
        rm -f sent.json
        verb post acme/app 7 --approve=true --bind || true
        sent="$(jq -r .event sent.json 2>/dev/null || true)"
        if [ "$sent" = APPROVE ]; then echo "$path post--approve yes"; else echo "$path post--approve no"; fi ;;
    esac
  done
}

ROWS="unrated:1 unrated:2 clean:1 clean:2 no-issue:1 no-issue:2 minor:1 minor:2 dismissed:1 dismissed:2 violated:1 violated:2 unmet:1 unmet:2 lost-list:1 lost-list:2 cleared-list:1 cleared-list:2 split:2 finding:1 finding:2
unconfirmed:2 misquoted:1 misquoted:2 unread:1 unread:2 ungraded:1 ungraded:2 uncovered:1 uncovered:2 interrupted:2 old-receipt:1 old-receipt:2 strange-result:1 strange-result:2 mixed:1 mixed:2 mixed-split:2 mixed-unjudged:2"
for spec in $ROWS; do
  while [ "$(jobs -pr | wc -l)" -ge 4 ]; do sleep 0.05; done
  (row "${spec%:*}" "${spec#*:}") >"$ROOT/rows/$spec" 2>&1 &
done
wait
cd "$ROOT"
# The rows above as one line each. A new way to say yes changes a line.
# `ready --check` answers "may a review start?", and after every no here one may:
# only a new review clears it. Whether the change can merge is what gate says.
expected() { # reason reviewers
  local approve=no
  case "$1" in
    clean | no-issue) echo "approve post--approve yes|$(answers yes yes yes)"; return ;;
    # Any open finding holds back an approval, a small one too.
    minor) echo "approve post--approve no|$(answers yes yes no)"; return ;;
    # Posted before anybody dismissed the finding, so that approval is a no.
    dismissed) echo "approve post--approve no|$(answers yes yes yes)"; return ;;
    # `run` and `record` refuse a finding without a severity, `post` takes it and
    # it counts as important. Nothing recorded: `ready` speaks of a change nobody
    # reviewed yet.
    unrated)
      if [ "$2" = 1 ]; then
        echo "approve post--approve no|record gate no|record ready yes|record ready--check yes|record post--approve no|post gate no|post ready no|post ready--check yes|both gate no|both ready no|both ready--check yes"
        return
      fi ;;
    # Only the receipt is strange here. The review `post` reads says met.
    strange-result) approve=yes ;;
  esac
  echo "approve post--approve $approve|$(answers no yes "$approve")"
}
answers() { # gate-and-ready ready--check post--approve
  echo "record gate $1|record ready $1|record ready--check $2|record post--approve $3|post gate $1|post ready $1|post ready--check $2|both gate $1|both ready $1|both ready--check $2"
}
for spec in $ROWS; do
  reviewers="${spec#*:} reviewer(s)"
  assert_eq "${spec%:*}, $reviewers" "$(expected "${spec%:*}" "${spec#*:}")" "$(paste -sd'|' "$ROOT/rows/$spec")"
done

# `run` says whether there is a review, not what the review says: a point called
# violated ends with 0 like one called unmet, so that a CI job goes on to post
# it. The gate rows above hold the no. A review with a hole still ends with 1.
for spec in violated:1 violated:2 split:2 unmet:1 unmet:2 mixed:1 mixed:2 mixed-split:2; do
  assert_eq "run ends with a review, ${spec%:*}, ${spec#*:} reviewer(s)" 0 "$(cat "$ROOT/${spec%:*}-${spec#*:}/run.exit")"
done
for spec in unconfirmed:2 misquoted:2 unread:2 ungraded:2 interrupted:2 mixed-unjudged:2; do
  assert_eq "run ends without one, ${spec%:*}, ${spec#*:} reviewer(s)" 1 "$(cat "$ROOT/${spec%:*}-${spec#*:}/run.exit")"
done
for spec in violated-2 split-2 mixed-2 mixed-split-2; do
  assert_file_grep "run names the point, $spec" "$ROOT/$spec.log" 'a reviewer says this point of the issue is not met: The line is new .* gate and post --approve say no'
  assert_eq "the review is posted as a comment, $spec" COMMENT "$(jq -r .event "$ROOT/$spec-post/sent.json")"
done

for spec in mixed-2 mixed-split-2; do
  assert_file_grep "run names the unmet point too, $spec" "$ROOT/$spec.log" 'a reviewer says this point of the issue is not met: The old line stays '
done

# Forcing past an open point is allowed, and says so where people read it.
cd "$ROOT/violated-1-approve"
if verb post acme/app 7 --approve=true --bind --force; then good "--force still approves"; else bad "--force refused: $(cat out.txt)"; fi
assert_eq "the posted text names the open point" "true" \
  "$(jq '.body | contains("approved with --force although the review says a point of the issue is not met: The line is new")' sent.json)"
assert_eq "post.json records what was forced" "approve-blocked: The line is new" \
  "$(jq -r '.forced[] | select(.detail) | "\(.reason): \(.detail)"' .verdict/state/7/post.json)"
cd "$ROOT/uncovered-1-approve"
if verb post acme/app 7 --approve=true --bind; then bad "an approval over missing coverage went through"; fi
assert_eq "the refusal names the reason and the way out" "1" \
  "$(grep -c 'refusing APPROVE.*read every changed line.*--force' out.txt)"
if verb post acme/app 7 --approve=true --bind --force; then good "--force approves without coverage"; else bad "--force refused: $(cat out.txt)"; fi
assert_eq "the posted text says that lines may be unread" "true" \
  "$(jq '.body | contains("approved with --force although the review does not say that it read every changed line")' sent.json)"
assert_eq "post.json records the forced coverage" "coverage-incomplete" \
  "$(jq -r '.forced[] | select(.detail) | .reason' .verdict/state/7/post.json)"

cd "$ROOT/old-receipt-1-post"
verb gate acme/app 7 --max-severity important --live skip || true
assert_file_grep "a receipt without the points is unknown, never met" out.txt \
  '^gate: spec         unknown  the stored review does not hold the points of the issue, an older verdict wrote it$'
assert_file_grep "and the way out is named" out.txt '^try: record or post the review again with this version of verdict'

cd "$ROOT/ungraded-1-record"
assert_eq "a review that grades no point says so in its receipt" "[]" "$(jq -c .spec_checks .verdict/state/7/record.json)"
verb gate acme/app 7 --max-severity important --live skip || true
assert_file_grep "nobody graded the points, whatever version wrote the receipt" out.txt \
  '^gate: spec         unknown  no reviewer graded the points of the issue$'
assert_file_grep "and the way out is a new review" out.txt 'run the review again, so that a reviewer grades every point'

# Two reviewers, one of them says violated: --force does not get past that, and
# the refusal says what does.
cd "$ROOT/violated-2-approve"
rc=0; verb post acme/app 7 --approve=true --bind --force || rc=$?
assert_eq "--force stops before a point two reviewers looked at" "1" "$rc"
assert_file_grep "and says what to do" out.txt 'change the code or correct the point, then review again; --force does not get past this'

# A stored review nobody can read is a no, on every verb that reads it, and
# never a reason not to review again.
damage() { # name file filter-or-command
  cp -R "$ROOT/clean-1-both" "$ROOT/damage-$1" && cd "$ROOT/damage-$1/.verdict/state/7"
  case "$2" in
    gone) rm findings.json ;;
    cut) head -c 200 "$3" >cut.json && mv cut.json "$3" ;;
    *) for file in post.json record.json; do jq "$3" "$file" >new.json && mv new.json "$file"; done ;;
  esac
  cd "$ROOT/damage-$1"
  local gate=yes ready=no check=yes
  verb gate acme/app 7 --max-severity important --live skip || gate=no
  ! { verb ready acme/app 7 && grep -q '^ready: yes' out.txt; } || ready=yes
  verb ready acme/app 7 --check || check=no
  assert_eq "$1: gate, ready and ready --check" "no no yes" "$gate $ready $check"
}
damage "no findings.json" gone
damage "post.json cut in half" cut post.json
damage "record.json cut in half" cut record.json
damage "points null" edit '.spec_checks = null'
damage "points an object" edit '.spec_checks = {}'
damage "points a text" edit '.spec_checks = "met"'
damage "points an empty list" edit '.spec_checks = []'
damage "a point that is no object" edit '.spec_checks += ["met"]'
damage "a point without a text" edit '.spec_checks[0].item = ""'

# All dimensions judge one review: a newer one that attests nothing does not
# borrow the coverage of the one posted before it.
cp -R "$ROOT/clean-1-post" "$ROOT/borrowed" && cd "$ROOT/borrowed"
rm -f .verdict/state/7/review.json
REASON=uncovered "$EVAL_CLI" run acme/app 7 --agent claude --finders 1 --rounds 1 >run.log 2>&1 || true
verb record acme/app 7 || bad "record: $(cat out.txt)"
if verb gate acme/app 7 --max-severity important --live skip; then bad "gate passed on the coverage of an older review"; else good "gate refuses a review without coverage"; fi
assert_file_grep "and says why" out.txt '^gate: coverage     unknown  stored coverage absent'
if verb ready acme/app 7 && grep -q '^ready: yes' out.txt; then bad "ready said yes"; else good "ready says no too"; fi
rm -f sent.json
verb post acme/app 7 --approve=true --bind || true
assert_file_grep "and post refuses the approval" out.txt 'refusing APPROVE.*review.json has no "coverage"'
if [ -f sent.json ]; then bad "post sent something: $(cat sent.json)"; else good "nothing was sent"; fi

cd "$ROOT"

eval_end

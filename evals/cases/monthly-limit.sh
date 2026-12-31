#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# One user, two repositories: your own monthly limit holds for both together,
# and a repository's for that one alone.
SANDBOX="$(cd "$EVAL_SANDBOX" && pwd)"
AGENTBIN="$SANDBOX/agentbin"
HOSTS="$SANDBOX/xdg/verdict"
mkdir -p "$AGENTBIN" "$HOSTS" "$SANDBOX/claude-state/debug"
export XDG_CONFIG_HOME="$SANDBOX/xdg" CLAUDE_CONFIG_DIR="$SANDBOX/claude-state"
MONTH="$(date -u +%Y-%m)"
KEPT="$XDG_STATE_HOME/verdict/spend/$MONTH.jsonl"

# Each launch costs four dollars and finds nothing. Beside a file "wait" the
# second reviewer does not come to an end.
cat >"$AGENTBIN/claude" <<'STUB'
#!/usr/bin/env bash
directive="${!#}"
artifact="${directive#*Write }"
artifact="${artifact%% FIRST with \{*}"
case "$artifact" in *finder-2*) [ ! -e "${0%/*}/wait" ] || sleep 30 ;; esac
echo '{"schema_version":"1","summary":"Reads fine.","findings":[],"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}' >"$artifact"
echo '{"type":"result","subtype":"success","is_error":false,"result":"done","total_cost_usd":4}'
STUB
chmod +x "$AGENTBIN/claude"
export PATH="$AGENTBIN:$PATH"

# repository NAME [CONFIG]: a checkout with a change, and its origin.
repository() {
  local dir="$SANDBOX/$1"
  mkdir -p "$dir/.verdict"
  git -C "$dir" init -q
  git -C "$dir" remote add origin "git@github.com:acme/$1.git"
  printf 'top\nold line\nbottom\n' >"$dir/notes.txt"
  local config="${2:-}"
  [ -n "$config" ] || config='{"schema_version":"1"}'
  printf '%s\n' "$config" >"$dir/.verdict/config.json"
  commit "$dir" base
  printf 'top\nnew line\nbottom\n' >"$dir/notes.txt"
  commit "$dir" change
}

commit() {
  git -C "$1" add -A
  git -C "$1" -c user.email=month@example.com -c user.name=month -c commit.gpgsign=false commit -qm "$2"
}

# limits USD: your own limit from here on.
limits() { printf '{"spend":{"monthly_budget_usd":%s}}\n' "$1" >"$HOSTS/settings.json"; }

review() {
  EVAL_SANDBOX="$SANDBOX/$1" run_review fetch-local acme/app work --base HEAD~1 --json -- notes.txt
  assert_exit "fetch in $1" 0
  EVAL_SANDBOX="$SANDBOX/$1" run_review run acme/app local-work --finders 1 --agent claude --json
}

repository app
repository site '{"schema_version":"1","defaults":{"monthly_budget_usd":5}}'

review app
assert_exit "a review without any limit" 0
assert_file_grep "is kept for the month, under its repository" "$KEPT" '"repository":"github.com/acme/app","usd":4' -F

limits 10
review site
assert_exit "a repository's limit does not see what another one cost" 0

limits 7
review app
assert_exit "your own limit counts both" 1
assert_refusal "your own limit" "spend-capped"
assert_json_field "it names the sum and where most of it went" true \
  '.error.message | (contains("month-to-date $8") and contains("github.com/acme/site $4"))'

limits 100
review site
assert_exit "the second review in a repository with a limit of 5" 0
review site
assert_exit "the third one is over it" 1
assert_json_field "it names this repository only" true \
  '.error.message | (contains("$5 exceeded in this repository") and contains("month-to-date $8"))'

rm -rf "${SANDBOX:?}/app"
limits 11
review site
assert_json_field "what a deleted clone cost still counts" true '.error.message | contains("month-to-date $12")'

echo 'not a receipt' >>"$KEPT"
review site
assert_refusal "a damaged file of the month, with a limit" "spend-unreadable"
assert_json_field "it names the line and what to do" true \
  '.error.message | (contains(" in line ") and contains("delete that line"))'

# no_limit WHAT: the file of the month is of no use, and nobody set a limit. The
# default run with its two reviewers goes on, and says once what is missing.
rm "$HOSTS/settings.json"
repository free
no_limit() {
  EVAL_SANDBOX="$SANDBOX/free" run_review fetch-local acme/app work --base HEAD~1 --json -- notes.txt
  EVAL_SANDBOX="$SANDBOX/free" run_review run acme/app local-work --agent claude --json
  assert_exit "$1, without a limit" 0
  assert_json_field "$1, told once" 1 '[.warnings[] | select(contains("the sum of the month lacks"))] | length'
}
no_limit "a damaged file of the month"
rm "$KEPT"
if [ "$(id -u)" != 0 ]; then
  chmod 500 "$(dirname "$KEPT")"
  no_limit "a folder that cannot be written"
  chmod 700 "$(dirname "$KEPT")"
else
  skip "root can write to a folder without write permission"
fi

# The first reviewer has said what it cost, then the run is killed.
touch "$AGENTBIN/wait"
rm -f "$KEPT"
repository killed
EVAL_SANDBOX="$SANDBOX/killed" run_review fetch-local acme/app work --base HEAD~1 --json -- notes.txt
(cd "$SANDBOX/killed" && PATH="$EVAL_STUBBIN:$PATH" exec "$EVAL_CLI" run acme/app local-work --agent claude --json >/dev/null 2>&1) &
run=$!
for _ in $(seq 100); do
  if grep -qs '"at_least_usd":4' "$KEPT"; then break; fi
  sleep 0.1
done
kill -9 "$run" 2>/dev/null || true
wait "$run" 2>/dev/null || true
rm "$AGENTBIN/wait"
# Nobody was left to clear its snapshot away, which is write-protected.
chmod -R u+w "$XDG_CACHE_HOME/verdict/snapshots"
assert_file_grep "a killed run leaves what its agents have cost" "$KEPT" '"repository":"github.com/acme/killed","at_least_usd":4' -F
limits 3
EVAL_SANDBOX="$SANDBOX/free" run_review fetch-local acme/app work --base HEAD~1 --json -- notes.txt
EVAL_SANDBOX="$SANDBOX/free" run_review run acme/app local-work --agent claude --json
assert_refusal "a killed run counts in another repository" "spend-capped"

# demo reviews in a folder that it throws away, and pays all the same.
export TMPDIR="$SANDBOX/demo-tmp"
mkdir "$TMPDIR"
repository shown
limits 100
EVAL_SANDBOX="$SANDBOX/shown" run_review demo --agent claude --json
assert_exit "a demo below the limit" 0
assert_file_grep "a demo is kept for the month, under the repository it reviewed" "$KEPT" \
  '"repository":"github.com/acme/shown","usd":4' -F
limits 1
EVAL_SANDBOX="$SANDBOX/shown" run_review demo --agent claude --json
assert_refusal "a demo over the limit" "spend-capped"
assert_json_field "it offers raising the limit, no consent" true \
  '.error.message | (contains("raise your own limit, spend.monthly_budget_usd") and (contains("consent") | not))'

assert_own_advice "a demo over the limit" demo

# Whoever asks for a known estimate is told which setting that is, and what the
# command at hand can do about it.
printf 'top\nnewest line\nbottom\n' >"$SANDBOX/shown/notes.txt"
for spend in '{"require_known_estimate":true}' '{"require_known_estimate":true,"monthly_budget_usd":100}'; do
  printf '{"spend":%s}\n' "$spend" >"$HOSTS/settings.json"
  EVAL_SANDBOX="$SANDBOX/shown" run_review demo --agent claude --json
  assert_known_estimate "demo with $spend" demo
  EVAL_SANDBOX="$SANDBOX/shown" run_review loop acme/app --agent claude --max-rounds 1 --no-sandbox --json
  assert_known_estimate "loop with $spend" loop
  EVAL_SANDBOX="$SANDBOX/shown" run_review fetch-local acme/app known --base HEAD~1 --json -- notes.txt
  assert_known_estimate "fetch-local with $spend" fetch-local
  EVAL_SANDBOX="$SANDBOX/shown" run_review fetch-local acme/app known --base HEAD~1 --consent-over-budget --json -- notes.txt
  EVAL_SANDBOX="$SANDBOX/shown" run_review run acme/app local-known --agent claude --json
  assert_known_estimate "run with $spend" run
done

eval_end

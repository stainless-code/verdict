#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# --max-cost-usd with the real program: what each launch may still cost, where
# the run stops, what is left of a review then, and how --resume goes on.
SANDBOX="$(cd "$EVAL_SANDBOX" && pwd)"
AGENTBIN="$SANDBOX/agentbin"
export CLAUDE_CONFIG_DIR="$SANDBOX/claude-state"
NOTES="$CLAUDE_CONFIG_DIR/debug"
mkdir -p "$AGENTBIN" "$NOTES"

# claude as it ends: it says what it cost, and "broke-off" makes it end with
# that error at exit 0. "stops" names the reviewer that ends at its limit.
cat >"$AGENTBIN/claude" <<'STUB'
#!/usr/bin/env bash
notes="$CLAUDE_CONFIG_DIR/debug"
directive="${!#}"
limit=none
for ((i = 1; i < $#; i++)); do
  if [ "${!i}" = --max-budget-usd ]; then n=$((i + 1)); limit="${!n}"; fi
done
artifact="${directive#*Write }"
artifact="${artifact%% FIRST with \{*}"
phase=one
case "$artifact" in *x-finder-1*) phase=x-finder-1 ;; *x-finder-2*) phase=x-finder-2 ;; esac
echo "$phase $limit" >>"$notes/launches"
echo '{"schema_version":"1","summary":"Reads fine.","findings":[],"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}' >"$artifact"
if [ "$(cat "$notes/stops" 2>/dev/null)" = "$phase" ]; then
  echo '{"type":"result","subtype":"error_max_budget_usd","is_error":true,"total_cost_usd":0.6}'
  exit "$(cat "$notes/exit")"
fi
echo "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"done\",\"total_cost_usd\":$(cat "$notes/cost")}"
STUB
chmod +x "$AGENTBIN/claude"
export PATH="$AGENTBIN:$PATH"

g() { git -C "$SANDBOX" -c user.email=cost@example.com -c user.name=cost -c commit.gpgsign=false "$@"; }
[ -d "$SANDBOX/.git" ] || g init -q
printf '/agentbin/\n/claude-state/\n/xdg/\n' >"$SANDBOX/.gitignore"
printf 'top\nold line\nbottom\n' >"$SANDBOX/notes.txt"
g add .gitignore notes.txt
g commit -qm base
printf 'top\nnew line\nbottom\n' >"$SANDBOX/notes.txt"
g commit -qam change
run_review fetch-local acme/app cost --base HEAD~1 --json -- notes.txt
assert_exit "fetch the change" 0

# review ARG...: one run, with the list of its launches in $launches.
review() {
  : >"$NOTES/launches"
  run_review run acme/app local-cost --agent claude "$@"
  launches="$(sort "$NOTES/launches" | paste -sd, -)"
  cat "$EVAL_OUT" "$EVAL_ERR" >"$SANDBOX/said.txt"
}

echo 0.25 >"$NOTES/cost"
review --finders 1
assert_eq "without a limit the agent gets none" "one none" "$launches"
assert_file_nogrep "and nothing is said about one" "$SANDBOX/said.txt" "max-cost-usd"
review --finders 1 --max-cost-usd 1
assert_exit "a review within its limit" 0
assert_eq "the only reviewer gets the whole limit" "one 1" "$launches"
assert_file_grep "it ends with what it cost" "$SANDBOX/said.txt" 'cost: $0.25 of --max-cost-usd 1' -F
review --finders 2 --max-cost-usd 1
assert_exit "two reviewers within the limit" 0
assert_eq "two reviewers get half each" "x-finder-1 0.5,x-finder-2 0.5" "$launches"

echo 5 >"$NOTES/cost"
review --finders 1 --max-cost-usd 1
assert_exit "a review whose one launch costs more ends well" 0
assert_file_grep "and says so" "$SANDBOX/said.txt" 'cost $5, more than --max-cost-usd 1' -F

echo 0.25 >"$NOTES/cost"
for exit in 0 1; do
  echo "$exit" >"$NOTES/exit"
  echo one >"$NOTES/stops"
  review --finders 1 --max-cost-usd 0.5 --json
  assert_exit "claude ends at its limit with exit $exit" 1
  assert_refusal "claude ends at its limit with exit $exit" "run-cost-limit"
  run_review record acme/app local-cost --json
  assert_refusal "what it left with exit $exit is no review" "review-unfinished"
done

echo x-finder-2 >"$NOTES/stops"
review --finders 2 --max-cost-usd 1 --json
assert_refusal "one of two ends at its limit" "run-cost-limit"
rm "$NOTES/stops"
review --finders 2 --resume --max-cost-usd 2
assert_exit "--resume finishes it" 0
assert_eq "and starts only the reviewer that was stopped" "x-finder-2 2" "$launches"
run_review record acme/app local-cost --json
assert_exit "the review records" 0

review --finders 1 --max-cost-usd 0 --json
assert_eq "a limit of nothing starts nothing" "" "$launches"

eval_end

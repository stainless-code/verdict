#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

STUB_SRC="$EVAL_ROOT/evals/fixtures/run-agent/agent-stub.sh"
SANDBOX="$(cd "$EVAL_SANDBOX" && pwd)"
DOCS="$SANDBOX/.verdict/state/local-docs"
SENSITIVE="$SANDBOX/.verdict/state/local-sensitive"
GIT_ID=(-c user.email=budget@example.com -c user.name=budget -c commit.gpgsign=false)
sandbox_git() { (cd "$EVAL_SANDBOX" && git "${GIT_ID[@]}" "$@"); }

CONFIG_AUTO='{"schema_version":"1","defaults":{"budget":"auto"}}'
CONFIG_SENSITIVE='{"schema_version":"1","defaults":{"budget":"auto","sensitive_paths":["notes.txt"]}}'

if [ ! -f "$STUB_SRC" ]; then
  bail "the committed stub agent is missing: $STUB_SRC"
fi
AGENTBIN="$SANDBOX/agentbin"
mkdir -p "$AGENTBIN"
cp "$STUB_SRC" "$AGENTBIN/claude"
chmod +x "$AGENTBIN/claude"
export PATH="$AGENTBIN:$PATH"
export CLAUDE_CONFIG_DIR="$SANDBOX/claude-state"
mkdir -p "$CLAUDE_CONFIG_DIR/debug"
export STUB_AGENT_LOG="$CLAUDE_CONFIG_DIR/debug/agent-argv.log"
unset REVIEW_BUDGET_USD REVIEW_PANEL REVIEW_MAX_BYTES REVIEW_MODEL || true

spawns() {
  if [ -f "$STUB_AGENT_LOG" ]; then
    grep -c '^cwd=' "$STUB_AGENT_LOG" 2>/dev/null || true
  else
    printf '0'
  fi
}

(
  cd "$EVAL_SANDBOX" || exit 99
  git init -q 2>/dev/null || true
  echo ".verdict/state/*" >.gitignore
  mkdir -p .verdict
  printf 'top\nold line\nbottom\n' >notes.txt
  printf '%s\n' "$CONFIG_AUTO" >.verdict/config.json
  git add .gitignore notes.txt
  git add -f .verdict/config.json
  git "${GIT_ID[@]}" commit -qm base
)
BASE_AUTO="$(sandbox_git rev-parse HEAD)"
(
  cd "$EVAL_SANDBOX" || exit 99
  printf 'top\nnew line\nbottom\n' >notes.txt
  git add notes.txt
  git "${GIT_ID[@]}" commit -qm docs-head
)
run_review fetch-local acme/app docs --base "$BASE_AUTO" --json -- notes.txt
assert_exit "the docs-only bundle is produced from the base" 0
assert_file_grep "the snapshot carries the base controls document" "$DOCS/controls/config.json" \
  '"budget":"auto"' "-F"

(
  cd "$EVAL_SANDBOX" || exit 99
  printf '%s\n' "$CONFIG_SENSITIVE" >.verdict/config.json
  printf 'top\nold line\nbottom\n' >notes.txt
  git add .verdict/config.json notes.txt
  git "${GIT_ID[@]}" commit -qm sensitive-base
)
BASE_SENSITIVE="$(sandbox_git rev-parse HEAD)"
(
  cd "$EVAL_SANDBOX" || exit 99
  printf 'top\nnew line\nbottom\n' >notes.txt
  git add notes.txt
  git "${GIT_ID[@]}" commit -qm sensitive-head
)
run_review fetch-local acme/app sensitive --base "$BASE_SENSITIVE" --json -- notes.txt
assert_exit "the sensitive-glob bundle is produced from the base" 0

before="$(spawns)"
export STUB_AGENT_MODE=write
run_review run acme/app local-docs --agent claude --json
assert_exit "a config default budget runs" 0
assert_envelope "config budget"
assert_eq "a docs-only diff pays one finder" "1" "$(( $(spawns) - before ))"
assert_json_field "the tier is light" "light" '.data.budget.tier'
assert_json_field "the config layer asked for it" "config" '.data.budget.source'
assert_json_field "the requested value is auto" "auto" '.data.budget.requested'
assert_json_field "the rule that decided is docs-or-test-only" "docs-or-test-only" '.data.budget.reasons[0]'
assert_json_field "one finder launched" "1" '.data.budget.finders'
assert_json_field "no cross-check launched" "off" '.data.budget.cross_check'
assert_json_field "the file count is the gate's own" "1" '.data.budget.files'
assert_json_field "launcher.json carries the same tier" "light" '.budget.tier' "$DOCS/launcher.json"
assert_json_field "launcher.json carries the same reason" "docs-or-test-only" '.budget.reasons[0]' "$DOCS/launcher.json"
assert_file_nogrep "no override is recorded when only the config asked" "$DOCS/launcher.json" "overridden_by" "-F"

before="$(spawns)"
run_review run acme/app local-docs --finders 2 --rounds 1 --agent claude --json
assert_exit "an explicit --finders 2 launches the two-finder pass" 0
assert_eq "two finders and both cross-checks spawn" "4" "$(( $(spawns) - before ))"
assert_json_field "an explicit --finders records no budget at all" "null" '.data.budget'
assert_file_grep "the capture names the flag as the finder source" "$DOCS/run.json" '"finder_source": "flag"' "-F"

before="$(spawns)"
run_review run acme/app local-docs --finders 1 --budget deep --agent claude --json
assert_exit "--finders 1 with a deep budget still runs" 0
assert_eq "--finders 1 wins the dispatch" "1" "$(( $(spawns) - before ))"
assert_json_field "the requested depth is still recorded" "deep" '.data.budget.requested'
assert_json_field "the recorded finder count is the one that launched" "1" '.data.budget.finders'
assert_json_field "a single finder records no cross-check" "off" '.data.budget.cross_check'
assert_json_field "the override names the winning lever" "finders" '.data.budget.overridden_by'

before="$(spawns)"
run_review run acme/app local-sensitive --budget auto --rounds 1 --agent claude --json
assert_exit "a sensitive path runs the deep pass" 0
assert_eq "deep pays two finders and both cross-checks" "4" "$(( $(spawns) - before ))"
assert_json_field "a glob outranks the docs-only rule" "deep" '.data.budget.tier'
assert_json_field "the flag layer asked for it" "flag" '.data.budget.source'
assert_json_field "the recorded reason names the glob" "sensitive-path: notes.txt" '.data.budget.reasons[0]'
assert_json_field "deep launches two finders" "2" '.data.budget.finders'
assert_json_field "deep records the cross-check it pays for" "opposite-finder" '.data.budget.cross_check'
assert_json_field "the coordinator's manifest carries the decision" "deep" '.budget.tier' "$SENSITIVE/launcher.json"
assert_json_field "the manifest names the budget as the finder source" "budget" '.finder_source' "$SENSITIVE/launcher.json"

before="$(spawns)"
run_review run acme/app local-sensitive --budget auto --print --json
assert_exit "rendering a deep tier refuses" 1
assert_refusal "deep render" "bad-flags"
assert_json_field "the refusal points at the override that outranks the budget" "true" \
  '.error.message | contains("use --finders 1")'
assert_eq "a refused render launched nothing" "$before" "$(spawns)"

before="$(spawns)"
run_review run acme/app local-sensitive --budget fast --agent claude --json
assert_exit "an unknown --budget refuses" 2
assert_file_grep "the usage error names the whole vocabulary" "$EVAL_ERR" \
  "--budget must be auto|light|standard|deep" "-F"
assert_eq "an unknown --budget launched nothing" "$before" "$(spawns)"

# A monthly limit adds up what the checkout has recorded, and a CI job starts
# without that. The program has to see the runner's own CI for the warning.
(
  cd "$EVAL_SANDBOX" || exit 99
  printf '%s\n' '{"schema_version":"1","defaults":{"monthly_budget_usd":100}}' >.verdict/config.json
  git add .verdict/config.json
  git "${GIT_ID[@]}" commit -qm monthly-base
)
BASE_MONTHLY="$(sandbox_git rev-parse HEAD)"
printf 'top\nnewer line\nbottom\n' >"$EVAL_SANDBOX/notes.txt"
sandbox_git commit -qam monthly-head
run_review fetch-local acme/app monthly --base "$BASE_MONTHLY" --json -- notes.txt
assert_exit "the bundle with a monthly limit is produced" 0
for ci in true 1 false ""; do
  want=true
  if [ -z "$ci" ] || [ "$ci" = false ]; then want=false; fi
  export CI="$ci"
  run_review run acme/app local-monthly --finders 1 --agent claude --json
  assert_exit "a run with a monthly limit and CI='$ci'" 0
  assert_json_field "with CI='$ci' the warning about the monthly limit is there: $want" "$want" \
    '[.warnings[] | select(startswith("your monthly limit of $100 counts only what this checkout has recorded"))] | length == 1'
done
unset CI

assert_stream_nogrep "the whole case made no host call" "$EVAL_STUBLOG" "stub-gh"

eval_end

#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

STUB_SRC="$EVAL_ROOT/evals/fixtures/run-agent/repair-stub.sh"
# shellcheck disable=SC2034 # SANDBOX is read by the assertions below
SANDBOX="$(cd "$EVAL_SANDBOX" && pwd)"
LOCAL=local-repair
LOCAL_DIR="$SANDBOX/.verdict/state/$LOCAL"
LAUNCHER="$LOCAL_DIR/launcher.json"

if [ ! -f "$STUB_SRC" ]; then
  bail "the committed repair stub agent is missing: $STUB_SRC"
fi
AGENTBIN="$SANDBOX/agentbin"
mkdir -p "$AGENTBIN"
cp "$STUB_SRC" "$AGENTBIN/claude"
chmod +x "$AGENTBIN/claude"
export PATH="$AGENTBIN:$PATH"
export CLAUDE_CONFIG_DIR="$SANDBOX/claude-state"
mkdir -p "$CLAUDE_CONFIG_DIR/debug"
export STUB_AGENT_LOG="$CLAUDE_CONFIG_DIR/debug/agent-argv.log"
export STUB_REPAIR_COUNT="$CLAUDE_CONFIG_DIR/debug/repair-count"

spawns() {
  if [ -f "$STUB_AGENT_LOG" ]; then
    grep -c '^cwd=' "$STUB_AGENT_LOG" 2>/dev/null || true
  else
    printf '0'
  fi
}

eval_mk_bundle "$LOCAL"

rm -f "$STUB_REPAIR_COUNT"
export STUB_REPAIR_MODE=fix-on-second
run_review run acme/app "$LOCAL" --finders 1 --agent claude --rounds 3 --json
assert_exit "invalid then valid exits 0" 0
assert_envelope "repair loop"
assert_json_field "rounds_to_valid is 2" "2" '.data.repair.rounds_to_valid'
assert_json_field "final_valid is true" "true" '.data.repair.final_valid'
assert_json_field "two attempts ran" "2" '.data.repair.attempts | length'
assert_json_field "round 1 failed its check" "false" '.data.repair.attempts[0].check_ok'
assert_json_field "round 2 passed its check" "true" '.data.repair.attempts[1].check_ok'
assert_json_field "round 1 carries problems" "true" '.data.repair.attempts[0].problems | length > 0'
assert_eq "exactly 2 agent processes ran" "2" "$(spawns)"
assert_file_grep "review.json is round 2's" "$LOCAL_DIR/review.json" \
  "Reviewed the change; one inline note" "-F"
assert_file_grep "human mode announces round 1" "$EVAL_ERR" "» round 1/3" "-F"
assert_file_grep "human mode announces round 2" "$EVAL_ERR" "» round 2/3" "-F"
for f in 01.review.json 01.check.json 02.review.json 02.check.json; do
  if [ -f "$LOCAL_DIR/.run.rounds/$f" ]; then
    good "per-round evidence kept: $f"
  else
    bad "per-round evidence missing: $f"
  fi
done
assert_file_grep "round 1 kept its invalid bytes" "$LOCAL_DIR/.run.rounds/01.review.json" \
  "not json first attempt" "-F"
assert_json_field "launcher.json records the loop" "2" '.repair.rounds_to_valid' "$LAUNCHER"
assert_json_field "launcher.json records both attempts" "2" '.attempts | length' "$LAUNCHER"

# The bundle has no spec, so points the agent made up count for nothing.
rm -f "$STUB_REPAIR_COUNT"
export STUB_REPAIR_MODE=spec-shape
run_review run acme/app "$LOCAL" --finders 1 --agent claude --rounds 2 --json
assert_exit "a made-up spec row costs no round" 0
assert_json_field "round 1 is valid" "1" '.data.repair.rounds_to_valid'

# With a spec it counts, and the first repair request shows what is missing.
printf '[{"source":"issue-1","role":"spec"}]\n' >"$LOCAL_DIR/context.json"
printf '<<<UNTRUSTED nonce=abc123 source=context>>>\nissue-1\n- Rename the line\n<<<END UNTRUSTED nonce=abc123>>>\n' >"$LOCAL_DIR/context.txt"
rm -f "$STUB_REPAIR_COUNT"
run_review run acme/app "$LOCAL" --finders 1 --agent claude --rounds 2 --json
assert_exit "a spec row without evidence is repaired in one round" 0
assert_json_field "round 1 names the shape" "write {path, line, quote}" '.data.repair.attempts[0].problems[0].fix'
rm "$LOCAL_DIR/context.json" "$LOCAL_DIR/context.txt"

rm -f "$STUB_REPAIR_COUNT"
before_spawns="$(spawns)"
export STUB_REPAIR_MODE=always-invalid
run_review run acme/app "$LOCAL" --finders 1 --agent claude --rounds 3 --json
assert_exit "an always-invalid agent refuses" 1
assert_refusal "repair exhausted" "bad-review-input"
assert_eq "exactly 3 agent processes ran" "3" "$(( $(spawns) - before_spawns ))"
if jq -e '.error.problems | length > 0' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "error.problems carries the final list"
else
  bad "error.problems is empty"
fi

rm -f "$STUB_REPAIR_COUNT"
before_spawns="$(spawns)"
export STUB_REPAIR_MODE=valid
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json
assert_exit "the default exits 0 on a valid first round" 0
assert_eq "a valid first round spends one of the two default rounds" "1" "$(( $(spawns) - before_spawns ))"
assert_json_field "the default runs two rounds" "2" '.data.repair.rounds'
assert_json_field "a valid first round is the round it took" "1" '.data.repair.rounds_to_valid'
assert_json_field "the default launcher records the loop" "2" '.repair.rounds' "$LAUNCHER"

rm -f "$STUB_REPAIR_COUNT"
before_spawns="$(spawns)"
run_review run acme/app "$LOCAL" --finders 1 --agent claude --rounds 1 --json
assert_exit "--rounds 1 exits 0" 0
assert_eq "--rounds 1 spawns exactly 1 agent process" "1" "$(( $(spawns) - before_spawns ))"
if jq -e '.data | has("repair") | not' <"$EVAL_OUT" >/dev/null 2>&1; then
  good "--rounds 1 carries no data.repair"
else
  bad "--rounds 1 gained data.repair"
fi
if jq -e 'has("repair") or has("attempts") | not' <"$LAUNCHER" >/dev/null 2>&1; then
  good "--rounds 1 launcher.json keeps the one-shot shape"
else
  bad "--rounds 1 launcher.json gained repair keys"
fi

before_spawns="$(spawns)"
run_review run acme/app "$LOCAL" --finders 1 --agent claude --print --rounds 2 --json
assert_exit "--print with --rounds refuses" 1
assert_refusal "--print with --rounds" "bad-flags"
for bad in 0 6 x; do
  run_review run acme/app "$LOCAL" --finders 1 --agent claude --rounds "$bad" --json
  assert_exit "--rounds $bad refuses" 1
  assert_refusal "--rounds $bad" "bad-flags"
done
assert_eq "no refusal launched an agent process" "$before_spawns" "$(spawns)"

eval_end

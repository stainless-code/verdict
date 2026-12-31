#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

SANDBOX="$(cd "$EVAL_SANDBOX" && pwd)"
LOCAL=local-custom
DIR="$SANDBOX/.verdict/state/$LOCAL"
LAUNCHER="$DIR/launcher.json"
SETTINGS_DIR="$SANDBOX/xdg/verdict"
SETTINGS="$SETTINGS_DIR/settings.json"
AGENTBIN="$SANDBOX/custombin"
export HOME="$SANDBOX/home"
STUB_LOG="$HOME/.custom-agent/custom-agent.log"
mkdir -p "$SETTINGS_DIR" "$AGENTBIN" "$HOME/.custom-agent"
export XDG_CONFIG_HOME="$SANDBOX/xdg"
export STUB_LOG

write_settings() {
  printf '%s\n' "$1" >"$SETTINGS"
}

write_settings '{"agents":{"local":{"binary":"custom-agent","args":["exec"],"prompt_flag":"-p","model_flag":"--model","install":"install custom-agent","state_locations":[".custom-agent"],"egress_hosts":["api.example.test"]}}}'

cat >"$AGENTBIN/custom-agent" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
printf 'argc=%s\n' "$#" >>"$STUB_LOG"
if [ -e "$HOME/.custom-agent/fail" ]; then
  echo "custom-agent: no answer" >&2
  exit 7
fi
i=0
for arg in "$@"; do
  printf 'arg[%s]=%s\n' "$i" "$(printf '%s' "$arg" | tr '\n' ' ')" >>"$STUB_LOG"
  i=$((i + 1))
done
if [ "${1:-}" != "exec" ] || [ "$#" -lt 3 ]; then
  echo "custom-agent: expected 'exec <flags> -p <directive>'" >&2
  exit 2
fi
prompt_at=0
for ((i = 1; i <= $#; i++)); do
  if [ "${!i}" = "-p" ]; then
    prompt_at=$i
  fi
done
if [ "$prompt_at" -ne "$(( $# - 1 ))" ]; then
  echo "custom-agent: -p must sit immediately before the directive" >&2
  exit 2
fi
directive="${!#}"
case "$directive" in
  *" FIRST with {"*)
    rest="${directive#*Write }"
    artifact="${rest%% FIRST with \{*}"
    ;;
  *" in place:"*)
    rest="${directive#*Update }"
    artifact="${rest%% in place:*}"
    ;;
  *)
    rest=""
    artifact=""
    ;;
esac
if [ -z "$artifact" ] || [ "$artifact" = "$rest" ]; then
  echo "custom-agent: the directive named no review path" >&2
  exit 2
fi
if [ -e "$HOME/.custom-agent/clean" ]; then
  printf '%s\n' '{"schema_version":"1","summary":"Reads fine.","findings":[],"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}' >"$artifact"
  if [ -e "$HOME/.custom-agent/dry" ]; then
    status=0
    "$(dirname "$0")/verdict" record acme/app local-custom --dry-run >"$HOME/.custom-agent/dry.out" 2>&1 || status=$?
    echo "status=$status" >>"$HOME/.custom-agent/dry.out"
    touch .verdict/state/written 2>/dev/null && echo "it can write there" >>"$HOME/.custom-agent/dry.out"
  fi
  exit 0
fi
printf '%s\n' '{"schema_version":"1","summary":"Nit: one note, nothing blocking.","findings":[{"path":"notes.txt","line":2,"side":"RIGHT","claim":"Nit: rename this line.","quote":"new line","confidence":"high","severity":"informational","rigor":"walked"}],"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}' >"$artifact"
STUB
chmod +x "$AGENTBIN/custom-agent"
export PATH="$AGENTBIN:$PATH"

eval_mk_bundle "$LOCAL"

run_review run acme/app "$LOCAL" --finders 1 --agent local --print --json -- --model test-model
assert_exit "a prefs-defined agent prints" 0
assert_envelope "custom agent --print"
assert_json_field "--print names the custom agent" "local" '.data.agent'
assert_json_field "--print names the custom binary" "custom-agent" '.data.binary'
assert_json_field "--print puts the prompt flag before the directive" \
  "custom-agent exec --model test-model -p [prompt]" \
  '.data.argv | "\(.[0:5] | join(" ")) [prompt]"'
assert_json_field "--print keeps the directive last" "true" \
  '.data.argv[-1] | startswith("Review acme/app local change local-custom")'

run_review run acme/app "$LOCAL" --finders 1 --agent local --json -- --model test-model
assert_exit "a prefs-defined agent needs the tooling opt-in" 1
assert_refusal "prefs agent without the opt-in" "agent-runs-code"

run_review run acme/app "$LOCAL" --finders 1 --agent local --allow-agent-tooling --json -- --model test-model
assert_exit "a prefs-defined agent that declares no shell posture refuses" 1
assert_refusal "prefs agent without a shell declaration" "agent-has-shell"

run_review run acme/app "$LOCAL" --finders 1 --agent local --allow-agent-tooling --allow-agent-shell --json -- --model test-model
assert_exit "a prefs-defined agent launches" 0
assert_envelope "custom agent launch"
assert_json_field "the launch accepts one fresh review" "true" '.data.artifact_fresh'
assert_json_field "the recorded argv replaces the directive" "true" \
  '(.data.argv | map(select(. == "<prompt>")) | length) == 1'
assert_json_field "launcher.json names the prefs source" "prefs" '.agent_source' "$LAUNCHER"
assert_json_field "launcher.json names the custom agent" "local" '.agent' "$LAUNCHER"
assert_json_field "launcher.json keeps the operator's model" "test-model" \
  '.argv | .[3]' "$LAUNCHER"
assert_file_grep "the agent got its subcommand" "$STUB_LOG" '^arg\[0\]=exec$'
assert_file_grep "the prompt flag sits before the directive" "$STUB_LOG" '^arg\[3\]=-p$'
assert_file_grep "the directive arrived last" "$STUB_LOG" \
  '^arg\[4\]=Review acme/app local change local-custom'
assert_file_grep "the agent wrote no extra argument" "$STUB_LOG" '^argc=5$'
assert_stream_nogrep "run made no host call" "$EVAL_STUBLOG" "stub-gh"

MINBIN="$SANDBOX/minbin"
mkdir -p "$MINBIN"
for tool in git jq sed grep cat dirname mkdir date env; do
  found="$(command -v "$tool" 2>/dev/null || true)"
  [ -n "$found" ] || continue
  ln -sf "$found" "$MINBIN/$tool"
done
set +e
(
  cd "$EVAL_SANDBOX" || exit 99
  PATH="$MINBIN" "$EVAL_CLI" run acme/app "$LOCAL" --agent local --allow-agent-tooling --allow-agent-shell --json >"$EVAL_OUT" 2>"$EVAL_ERR"
)
# shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit in the caller
EVAL_STATUS=$?
set -e
assert_exit "a missing custom binary refuses" 1
assert_refusal "missing custom binary" "agent-missing"
assert_json_field "the refusal names the prefs install hint" "true" \
  '.error.message | contains("install custom-agent")'

run_review run acme/app "$LOCAL" --finders 1 --agent nope --json
assert_exit "an unknown name refuses" 1
assert_refusal "unknown custom name" "unknown-agent"
assert_json_field "the refusal labels the prefs source" "true" \
  '.error.message | contains("operator-defined in prefs: local")'

# The procedure tells the agent to check its own review with a dry run. The
# sandbox lets it write beside no bundle.
cp "$EVAL_CLI" "$AGENTBIN/verdict"
touch "$HOME/.custom-agent/clean" "$HOME/.custom-agent/dry"
run_review run acme/app "$LOCAL" --finders 1 --agent local --allow-agent-tooling --allow-agent-shell --json
assert_exit "a review that checks itself" 0
assert_file_grep "the agent's dry run works in the sandbox" "$HOME/.custom-agent/dry.out" "status=0"
assert_file_nogrep "where the agent can write no lock" "$HOME/.custom-agent/dry.out" "it can write there"
rm "$HOME/.custom-agent/dry"

two_reviewers() {
  run_review run acme/app "$LOCAL" --finders 2 --agent local --allow-agent-tooling --allow-agent-shell --json "$@"
}
two_reviewers
assert_exit "two reviewers review" 0
run_review record acme/app "$LOCAL" --json
assert_exit "their review records" 0
touch "$HOME/.custom-agent/fail"
two_reviewers
assert_exit "both reviewers fail" 7
run_review record acme/app "$LOCAL"
assert_exit "record refuses what they left" 1
cat "$EVAL_OUT" "$EVAL_ERR" >"$SANDBOX/record.txt"
assert_file_grep "record names both that failed" "$SANDBOX/record.txt" "x-finder-1 agent-failed, x-finder-2 agent-failed"
assert_file_grep "record names the way on" "$SANDBOX/record.txt" "try: finish it with the same 'verdict run' command plus --resume"
assert_file_nogrep "record calls no review one of an earlier state" "$SANDBOX/record.txt" "earlier state"
run_review gate acme/app "$LOCAL" --max-severity important --live skip
assert_exit "gate says no" 1
cat "$EVAL_OUT" "$EVAL_ERR" >"$SANDBOX/gate.txt"
assert_file_grep "gate names the way on" "$SANDBOX/gate.txt" "with the same verdict run command plus --resume"
assert_file_nogrep "gate sends nobody to a file that is gone" "$SANDBOX/gate.txt" "gaps in review.json"
rm "$HOME/.custom-agent/fail"
two_reviewers --resume
assert_exit "the way it names works" 0
run_review record acme/app "$LOCAL" --json
assert_exit "and records" 0

rm -f "$DIR/review.json" "$DIR/launcher.json"
printf '%s\n' '{"schema_version":"1","agents":{"local":{"binary":"custom-agent"}}}' >"$EVAL_SANDBOX/.verdict/config.json"
write_settings '{}'
run_review run acme/app "$LOCAL" --finders 1 --agent local --json
assert_exit "a repo config cannot define an agent" 1
assert_refusal "repo config is not an agent source" "unknown-agent"
assert_json_field "the refusal says no operator agent is defined" "true" \
  '.error.message | contains("operator-defined in prefs: none")'
rm -f "$EVAL_SANDBOX/.verdict/config.json"

write_settings '{"agents":{"claude":{"binary":"custom-agent"}}}'
run_review run acme/app "$LOCAL" --finders 1 --agent claude --print --json
assert_exit "a colliding name refuses bad-settings" 1
assert_refusal "collision" "bad-settings"
assert_json_field "the refusal names the agents key" "true" \
  '.error.message | contains("agents.claude")'

eval_end

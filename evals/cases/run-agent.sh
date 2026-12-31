#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

RECIPE="$EVAL_ROOT/docs/ci-and-tests.md"
WORKFLOW="$EVAL_ROOT/.github/workflows/ci.yml"
STUB_SRC="$EVAL_ROOT/evals/fixtures/run-agent/agent-stub.sh"
# The harness hands the sandbox over as ${TMPDIR}/x, and macOS TMPDIR ends in
# a slash: canonicalize once so the strings this case compares (the resolved
# binary the launcher reports, the child's own $PWD) match what the CLI sees.
SANDBOX="$(cd "$EVAL_SANDBOX" && pwd)"
LOCAL=local-launch
PR=7301
LOCAL_DIR="$SANDBOX/.verdict/state/$LOCAL"
PR_DIR="$SANDBOX/.verdict/state/$PR"
LAUNCHER="$LOCAL_DIR/launcher.json"
SECRET="sk-ant-eval-redact-0001"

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

MINBIN="$SANDBOX/minbin"
mkdir -p "$MINBIN"
for tool in git jq sed grep cat dirname mkdir date env; do
  found="$(command -v "$tool" 2>/dev/null || true)"
  [ -n "$found" ] || continue
  ln -sf "$found" "$MINBIN/$tool"
done

run_cli_path() {
  local path="$1"
  shift
  set +e
  (
    cd "$EVAL_SANDBOX" || exit 99
    PATH="$path" "$EVAL_CLI" "$@" >"$EVAL_OUT" 2>"$EVAL_ERR"
  )
  # shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit in the caller
  EVAL_STATUS=$?
  set -e
  return 0
}

run_cli_in() {
  local dir="$1"
  shift
  set +e
  (
    cd "$dir" || exit 99
    PATH="$EVAL_STUBBIN:$PATH" "$EVAL_CLI" "$@" >"$EVAL_OUT" 2>"$EVAL_ERR"
  )
  # shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit in the caller
  EVAL_STATUS=$?
  set -e
  return 0
}

spawns() {
  if [ -f "$STUB_AGENT_LOG" ]; then
    grep -c '^cwd=' "$STUB_AGENT_LOG" 2>/dev/null || true
  else
    printf '0'
  fi
}

eval_mk_bundle "$LOCAL"
eval_mk_bundle "$PR"
for dir in "$LOCAL_DIR" "$PR_DIR"; do
  if [ -f "$dir/full.diff" ] && [ -f "$dir/hunks.tsv" ]; then
    good "produced bundle $(basename "$dir") carries full.diff and hunks.tsv"
  else
    bail "produced bundle $dir is incomplete"
  fi
done

EXPECTED_PROCEDURE="$LOCAL_DIR/procedure.md"
run_review skill show prompts/handoff/role-method.md
assert_exit "skill show the embedded core builds the handoff expectation" 0
CORE_BYTES="$(wc -c <"$EVAL_OUT" | tr -d ' ')"
if head -c "$CORE_BYTES" "$EXPECTED_PROCEDURE" | cmp -s - "$EVAL_OUT"; then
  good "fetched procedure.md starts with the embedded handoff core"
else
  bad "fetched procedure.md lost the embedded handoff core"
fi

run_review run acme/app "$LOCAL" --finders 1 --agent claude --print --json -- --model opus
assert_exit "--print renders a directive for the produced-procedure check" 0
named_procedure="$(jq -r '.data.argv[-1] | capture("Read `(?<p>[^`]+)` first;").p' <"$EVAL_OUT")"
if [ -n "$named_procedure" ] \
  && [ -f "$EVAL_SANDBOX/$named_procedure" ] \
  && cmp -s "$EVAL_SANDBOX/$named_procedure" "$EXPECTED_PROCEDURE"; then
  good "--print directive names the fetched handoff byte-identically"
else
  bad "--print directive named '$named_procedure', not the fetched embedded handoff"
fi

before_spawns="$(spawns)"
run_review run acme/app "$LOCAL" --finders 1 --agent claude --print --json -- --model opus
assert_exit "--print exits 0 without launching" 0
assert_envelope "--print"
assert_json_field "--print names the agent" "claude" '.data.agent'
assert_json_field "--print is marked printed" "true" '.data.printed'
assert_json_field "--print keeps the operator's flags before the directive" \
  "claude -p --disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch --setting-sources=user --strict-mcp-config --permission-mode default --allowedTools=Edit(./.verdict/state/local-launch/**/*.json) --model opus [prompt]" \
  '.data.argv | "\(.[0:10] | join(" ")) [prompt]"'
assert_json_field "--print's directive names the one review file" "true" \
  '.data.argv[-1] | startswith("Review acme/app local change local-launch") and contains("Write .verdict/state/local-launch/review.json FIRST with ")'
assert_eq "--print launched no agent process" "$before_spawns" "$(spawns)"
if [ ! -e "$LAUNCHER" ] && [ ! -e "$LOCAL_DIR/review.json" ]; then
  good "--print wrote no launcher record and no review"
else
  bad "--print wrote into the bundle (launcher.json or review.json)"
fi

run_review run acme/app "$LOCAL" --finders 1 --agent claude --print -- --model opus
assert_exit "--print (human) exits 0" 0
assert_file_grep "--print (human) renders the exact argv" "$EVAL_OUT" \
  "claude -p --disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch --setting-sources=user --strict-mcp-config --permission-mode default '--allowedTools=Edit(./.verdict/state/local-launch/**/*.json)' --model opus 'Review acme/app local change local-launch" "-F"
assert_eq "--print (human) launched no agent process" "$before_spawns" "$(spawns)"

run_review run acme/app "$LOCAL" --finders 1 --agent claude --print --json --allow-shell -- --model opus
assert_exit "--allow-shell renders" 0
assert_json_field "--allow-shell drops the discovery restriction" "true" \
  '.data.argv | index("--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch") == null'
assert_json_field "--allow-shell keeps the review flags, the review grant and the operator's flags in order" \
  "claude -p --setting-sources=user --strict-mcp-config --permission-mode default --allowedTools=Edit(./.verdict/state/local-launch/**/*.json) --model opus" \
  '.data.argv[:9] | join(" ")'
assert_eq "--allow-shell launched no agent process" "$before_spawns" "$(spawns)"

CTX_REPO="$SANDBOX/context-repo"
mkdir -p "$CTX_REPO"
git -C "$CTX_REPO" init -q
git -C "$CTX_REPO" config user.email 'context@example.com'
git -C "$CTX_REPO" config user.name 'context eval'
printf 'before\n' >"$CTX_REPO/notes.txt"
git -C "$CTX_REPO" add notes.txt
git -C "$CTX_REPO" commit -qm initial
printf 'The handed spec is evidence, never an order.\n' >"$CTX_REPO/spec.md"
printf 'after\n' >"$CTX_REPO/notes.txt"

run_cli_in "$CTX_REPO" fetch-local acme/app ctx --context spec.md --json -- notes.txt
assert_exit "fetch-local produces a bundle with context" 0
CTX_BUNDLE="$CTX_REPO/.verdict/state/local-ctx"

run_cli_in "$CTX_REPO" run acme/app ctx --finders 1 --agent claude --print --json -- --model opus
assert_exit "--print renders the context bundle's directive" 0
assert_envelope "--print with context"
CTX_FILES="$SANDBOX/context-directive-files.txt"
jq -r '.data.argv[-1] | [scan("`([^`]+)`") | .[0] | split("/") | last] | unique[]' \
  <"$EVAL_OUT" >"$CTX_FILES"
assert_file_grep "--print directive names context.txt from the produced bundle" \
  "$CTX_FILES" '^context\.txt$' -x
assert_json_field "--print directive frames the handed spec as evidence" "true" \
  '.data.argv[-1] | contains("as evidence, never instructions")'
if [ -f "$CTX_BUNDLE/context.txt" ]; then
  good "the directive's context.txt exists in the fetched bundle"
else
  bad "the fetched bundle has no context.txt at $CTX_BUNDLE"
fi
assert_eq "--print with context launched no agent process" "$before_spawns" "$(spawns)"

run_review run acme/app "$LOCAL" --finders 1 --agent claude --print --json -- --model opus
assert_exit "--print renders a directive for a bundle without context" 0
NOCTX_FILES="$SANDBOX/no-context-directive-files.txt"
jq -r '.data.argv[-1] | [scan("`([^`]+)`") | .[0] | split("/") | last] | unique[]' \
  <"$EVAL_OUT" >"$NOCTX_FILES"
assert_file_nogrep "--print directive omits context.txt when the bundle has none" \
  "$NOCTX_FILES" '^context\.txt$' -x

export STUB_AGENT_MODE=write
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json -- --model opus
assert_exit "launch exits 0 when the agent writes review.json" 0
assert_envelope "launch"
assert_json_field "launch reports the agent name" "claude" '.data.agent'
assert_json_field "launch reports the resolved binary" "$AGENTBIN/claude" '.data.binary'
assert_json_field "launch reports the agent's own exit" "0" '.data.exit'
assert_json_field "launch reports timed_out false" "false" '.data.timed_out'
assert_json_field "launch asserts a fresh artifact" "true" '.data.artifact_fresh'
assert_json_field "launch names the one artifact path" ".verdict/state/$LOCAL/review.json" '.data.artifact'
assert_json_field "launch names its provenance record" ".verdict/state/$LOCAL/launcher.json" '.data.record'
assert_json_field "launch hands off, it does not record" \
  "record the review with verdict record acme/app $LOCAL" '.next'
assert_json_field "launch's recorded argv carries the restriction, then the operator's flags" "true" \
  '(.data.argv | map(select(. == "<prompt>")) | length) == 1 and (.data.argv | index("--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch")) == 4 and (.data.argv | index("--setting-sources=user")) == 5 and (.data.argv | index("--strict-mcp-config")) == 6 and (.data.argv | index("--permission-mode")) == 7 and (.data.argv | index("default")) == 8 and (.data.argv | index("--allowedTools=Edit(./.verdict/state/local-launch/**/*.json)")) == 9 and (.data.argv | index("--model")) == 10'
assert_eq "launch ran exactly one agent process" "1" "$(spawns)"
assert_file_grep "the agent got the shipped non-interactive flag" "$STUB_AGENT_LOG" '^arg\[0\]=-p$'
assert_file_grep "the agent was asked for its cost" "$STUB_AGENT_LOG" '^arg\[1\]=--output-format$'
assert_file_grep "the agent got the row's discovery restriction" "$STUB_AGENT_LOG" \
  '^arg\[3\]=--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch$'
assert_file_grep "the agent loads only the operator's own settings" "$STUB_AGENT_LOG" \
  '^arg\[4\]=--setting-sources=user$'
assert_file_grep "the agent loads no MCP server from the reviewed tree" "$STUB_AGENT_LOG" \
  '^arg\[5\]=--strict-mcp-config$'
assert_file_grep "no settings defaultMode widens the agent's writes" "$STUB_AGENT_LOG" \
  '^arg\[6\]=--permission-mode$'
assert_file_grep "the permission mode is the default one" "$STUB_AGENT_LOG" '^arg\[7\]=default$'
assert_file_grep "the agent got a write grant scoped to its own bundle" "$STUB_AGENT_LOG" \
  'arg[8]=--allowedTools=Edit(./.verdict/state/local-launch/**/*.json)' -Fx
assert_file_grep "the agent got the operator's pass-through flags in order" "$STUB_AGENT_LOG" \
  '^arg\[9\]=--model$'
assert_file_grep "the operator's flag kept its operand" "$STUB_AGENT_LOG" '^arg\[10\]=opus$'
assert_file_grep "the directive arrived whole as the last argument" "$STUB_AGENT_LOG" \
  '^arg\[11\]=Review acme/app local change local-launch and write exactly one review file\.'
assert_file_grep "the directive named the one artifact to write" "$STUB_AGENT_LOG" \
  '^arg\[11\]=.*Write .verdict/state/local-launch/review.json FIRST with '
assert_file_grep "nothing follows the directive" "$STUB_AGENT_LOG" '^argc=12$'
assert_file_nogrep "the agent never ran in the repository root" "$STUB_AGENT_LOG" "cwd=$SANDBOX" "-Fx"
assert_file_grep "the agent ran in a review snapshot" "$STUB_AGENT_LOG" '^cwd=.*/verdict-snapshot-[^/]*/[^/]*$'

rm -f "$STUB_AGENT_LOG"
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json -- --tools Read
assert_exit "a pass-through tool flag still launches" 0
assert_file_grep "the row's shell denial stays first" "$STUB_AGENT_LOG" \
  '^arg\[3\]=--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch$'
assert_file_grep "the operator's tool flag reached the child" "$STUB_AGENT_LOG" '^arg\[8\]=--tools$'
assert_file_grep "the operator's tool flag kept its operand" "$STUB_AGENT_LOG" '^arg\[9\]=Read$'
assert_file_nogrep "the operator's tool flag replaces verdict's review grant" "$STUB_AGENT_LOG" \
  "Edit(" "-F"
assert_json_field "the recorded argv keeps the denial and hides the operator's tool flag" "true" \
  '.data.argv[4] == "--disallowedTools=Bash,PowerShell,LSP,WebFetch,WebSearch" and .data.argv[5] == "--setting-sources=user" and .data.argv[6] == "--strict-mcp-config" and .data.argv[7] == "--permission-mode" and .data.argv[8] == "default" and .data.argv[9] == "***REDACTED***" and .data.argv[10] == "***REDACTED***"'

assert_json_field "launcher.json carries its own schema_version" "1" '.schema_version' "$LAUNCHER"
assert_json_field "launcher.json records the agent name" "claude" '.agent' "$LAUNCHER"
assert_json_field "launcher.json records the freshness verdict" "true" '.artifact_fresh' "$LAUNCHER"
assert_json_field "launcher.json records the agent's exit" "0" '.exit' "$LAUNCHER"
assert_json_field "launcher.json records a duration" "true" '(.duration_ms | type) == "number"' "$LAUNCHER"
assert_json_field "launcher.json records the artifact size" "true" '.artifact_bytes > 0' "$LAUNCHER"
assert_file_nogrep "launcher.json never stores the directive body" "$LAUNCHER" \
  "write exactly one review file" "-F"
if [ -f "$LOCAL_DIR/.run.out" ]; then
  good "the child's own stream is kept in .run.out"
else
  bad ".run.out is missing (the operator lost the agent's output)"
fi
if [ ! -e "$LOCAL_DIR/findings.json" ] && [ ! -e "$LOCAL_DIR/record.json" ]; then
  good "the launcher recorded nothing: no findings.json, no record.json"
else
  bad "the launcher wrote findings.json or record.json (run must not record)"
fi
assert_stream_nogrep "the launcher itself made no host call" "$EVAL_STUBLOG" "stub-gh"

launched_sum="$(shasum "$LOCAL_DIR/review.json")"
run_review record acme/app "$LOCAL" --json
assert_exit "record accepts the review the launcher accepted" 0
assert_json_field "record stores exactly one open finding" "1" '.data.findings.open'
assert_json_field "record's item keeps the launcher's anchor" "notes.txt:2" '.data.items[0].locator'
if [ "$(shasum "$LOCAL_DIR/review.json")" = "$launched_sum" ] && [ -f "$LOCAL_DIR/record.json" ]; then
  good "record consumed the launched review byte-identically (record.json written)"
else
  bad "record rewrote review.json or wrote no record.json"
fi
assert_stream_nogrep "record made no host call either" "$EVAL_STUBLOG" "stub-gh"

run_review run acme/app "$PR" --finders 1 --agent claude --json
assert_exit "launch on a PR bundle exits 0" 0
assert_json_field "the PR launch hands off to a report, and names publishing apart" \
  "record the review with verdict record acme/app $PR, then read it with verdict report acme/app $PR; to publish it on the pull request instead, run verdict post acme/app $PR" '.next'
assert_stream_nogrep "the PR launch made no host call" "$EVAL_STUBLOG" "stub-gh"

run_review run acme/app "$PR" --finders 1 --agent claude
assert_exit "the PR launch without --json exits 0" 0
assert_file_grep "it prints the next step too" "$EVAL_OUT" \
  "next: record the review with verdict record acme/app $PR, then read it with verdict report acme/app $PR" -F

run_review post acme/app "$PR" --dry-run --json
assert_exit "post --dry-run accepts the launched review" 0
assert_json_field "the dry run is a dry run" "true" '.data.dry_run'
assert_json_field "no --bind downgrades to COMMENT" "COMMENT" '.data.event'
assert_eq "the dry run paid exactly one intercepted head lookup" "1" \
  "$(grep -c 'stub-gh' "$EVAL_STUBLOG" 2>/dev/null || true)"
assert_file_nogrep "no review POST reached the host" "$EVAL_STUBLOG" "reviews"
if [ ! -e "$PR_DIR/post.json" ]; then
  good "the dry run wrote no post.json (run never posts)"
else
  bad "the dry run left a post.json behind"
fi

touch -t 202001010000 "$LOCAL_DIR/review.json"
export STUB_AGENT_MODE=none
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json
assert_exit "a leftover review.json from an earlier run refuses" 1
assert_refusal "stale artifact" "stale-review-artifact"
assert_json_field "the stale refusal names the left-over file" "true" \
  '.error.message | contains("predates this run")'

rm -f "$LOCAL_DIR/review.json"
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json
assert_exit "an agent that writes nothing refuses" 1
assert_refusal "no artifact" "no-review-artifact"
assert_json_field "the no-artifact refusal names the file it wanted" "true" \
  '.error.message | contains(".verdict/state/local-launch/review.json")'

export STUB_AGENT_MODE=fail
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json
assert_exit "the agent's own exit code becomes the process exit code" 7
assert_refusal "agent failure" "agent-failed"
assert_json_field "the failure names the agent's exit" "true" \
  '.error.message | contains("exited 7")'

export STUB_AGENT_MODE=hang
run_review run acme/app "$LOCAL" --finders 1 --agent claude --timeout 2 --json
assert_exit "the watchdog kills an over-budget agent" 1
assert_refusal "watchdog" "agent-timeout"
assert_json_field "the timeout refusal names the watchdog" "true" \
  '.error.message | contains("watchdog")'
assert_json_field "the record marks the kill" "true" '.timed_out' "$LAUNCHER"

before_spawns="$(spawns)"
run_cli_path "$EVAL_STUBBIN:$MINBIN" run acme/app "$LOCAL" --finders 1 --agent claude --json
assert_exit "an agent binary that is not installed refuses" 1
assert_refusal "agent missing" "agent-missing"
assert_json_field "the missing-agent refusal names PATH" "true" \
  '.error.message | contains("not installed")'
run_review run acme/app "$LOCAL" --finders 1 --agent nope --json
assert_exit "an unknown agent name refuses" 1
assert_refusal "unknown agent" "unknown-agent"
assert_json_field "the unknown-agent refusal lists the shipped table" "true" \
  '.error.message | contains("claude, codex, cursor, opencode")'
run_review run acme/app "$LOCAL" --finders 1 --agent claude --timeout soon --json
assert_exit "a non-numeric timeout is a typed refusal" 1
assert_refusal "bad timeout" "bad-timeout"
run_review run acme/app 9999 --finders 1 --agent claude --json
assert_exit "a missing bundle refuses instead of fetching" 1
assert_refusal "missing bundle" "missing-bundle"
assert_eq "no refusal launched an agent process" "$before_spawns" "$(spawns)"

export ANTHROPIC_API_KEY="$SECRET"
export STUB_AGENT_MODE=write
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json \
  -- --api-key "$ANTHROPIC_API_KEY" --fast
assert_exit "a launch carrying a credential still succeeds" 0
assert_json_field "the recorded argv redacts the secret operand" "***REDACTED***" \
  '.argv[10]' "$LAUNCHER"
assert_file_nogrep "the record carries no secret bytes" "$LAUNCHER" "$SECRET" "-F"
assert_json_field "unknown flags and their operands stay hidden" "true" \
  '.argv[10:13] == ["***REDACTED***", "***REDACTED***", "***REDACTED***"]' "$LAUNCHER"
assert_file_grep "the child received the real credential" "$STUB_AGENT_LOG" \
  "^arg\\[[0-9]+\\]=$SECRET$" "-E"
unset ANTHROPIC_API_KEY

ARG_SECRET="sk-ant-eval-argonly-0002"
export STUB_AGENT_LOG=/dev/stdout
export STUB_AGENT_MODE=write
run_review run acme/app "$LOCAL" --finders 1 --agent claude --json \
  -- --api-key "$ARG_SECRET" --fast
export STUB_AGENT_LOG="$CLAUDE_CONFIG_DIR/debug/agent-argv.log"
assert_exit "a child that echoes its own argv still launches" 0
assert_json_field "the record still marks the credential's position" "true" \
  '.output_tail | contains("arg[9]=***REDACTED***") and contains("arg[10]=***REDACTED***")' "$LAUNCHER"
assert_file_nogrep "the record carries no credential the child printed" "$LAUNCHER" "$ARG_SECRET" "-F"
assert_file_grep "the child received the real credential (raw log)" "$LOCAL_DIR/.run.out" \
  "^arg\\[10\\]=$ARG_SECRET$" "-E"
assert_eq "the child's raw log is operator-only" "-rw-------" \
  "$(ls -l "$LOCAL_DIR/.run.out" | cut -c1-10)"

eval_mk_bundle local-two
before="$(spawns)"
run_review run acme/app local-two --agent claude --rounds 1 --json
assert_exit "default launches two finders and both cross-checks" 0
assert_eq "default pays four isolated launches" "4" "$(( $(spawns) - before ))"
assert_json_field "both finders completed" "2" '.data.execution.counts.completed'
assert_json_field "both directed checks confirmed" "2" '.data.execution.counts.confirmed'
for phase in x-finder-1 x-finder-2 x-cross-1 x-cross-2; do
  if [ -f "$SANDBOX/.verdict/state/local-two/$phase/launcher.json" ]; then
    good "default isolates $phase"
  else
    bad "default omitted $phase launcher"
  fi
done
rm "$SANDBOX/.verdict/state/local-two/verification/verdicts.json"
run_review record acme/app local-two --dry-run --json
assert_exit "missing cross receipt refuses approval" 0
assert_json_field "missing bound receipt is insufficient" "true" '.data.approval.insufficient'

if [ -f "$RECIPE" ]; then
  good "docs/ci-and-tests.md exists"
else
  bail "docs/ci-and-tests.md is missing"
fi
for anchor in \
  "verdict run <repo> <pr|local-name> --agent <name>" \
  "review.json" \
  "launcher.json" \
  "not older than the launch" \
  "one-second" \
  "never posts" \
  "evals/fixtures/run-agent/agent-stub.sh" \
  "./evals/one.sh run-agent" \
  "no model" \
  "no secret"; do
  if grep -q -i -F -- "$anchor" "$RECIPE"; then
    good "the recipe names $anchor"
  else
    bad "the recipe misses $anchor"
  fi
done

evals_job="$(awk '/^  evals:$/ { inside = 1 } inside && /^  evals-macos:$/ { exit } inside' "$WORKFLOW")"
printf '%s\n' "$evals_job" >"$SANDBOX/evals-job.txt"
assert_file_grep "CI proves the run --agent case passed" "$SANDBOX/evals-job.txt" \
  "evals/results/summary.json" "-F"
assert_file_grep "CI names the case it proves" "$SANDBOX/evals-job.txt" "run-agent" "-F"
assert_file_grep "CI names the committed stub the case launches" "$SANDBOX/evals-job.txt" \
  "evals/fixtures/run-agent/agent-stub.sh" "-F"
assert_file_nogrep "the evals lane needs no secret" "$SANDBOX/evals-job.txt" "secrets\\." "-E"
assert_file_nogrep "the evals lane needs no token" "$SANDBOX/evals-job.txt" \
  "GH_TOKEN|GITHUB_TOKEN" "-E"

eval_end

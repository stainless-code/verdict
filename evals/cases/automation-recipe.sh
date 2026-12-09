#!/usr/bin/env bash
#
# STA-300: the first-party CI recipe ships a working agent step, not a
# placeholder. The case grades the workflow as the artifact it is: the Agent
# review step must invoke `verdict run --agent` (never echo a placeholder),
# the step's own `run:` body is extracted and executed offline against a
# produced PR bundle with a stub agent and the stub gh, and a stub that writes
# nothing must still fail the job through the fresh-artifact guard. The doc
# page must match what the workflow ships.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

RECIPE="$EVAL_ROOT/docs/ci-recipe.md"
WORKFLOW="$EVAL_ROOT/action.yml"
# The stub agent the recipe case launches: a cooperating script with no model,
# no credential, and no host, copied onto PATH under every shipped binary name.
STUB_SRC="$EVAL_ROOT/evals/fixtures/run-agent/agent-stub.sh"
SANDBOX="$(cd "$EVAL_SANDBOX" && pwd)"
PR_BUNDLE=4242
PR_DIR="$SANDBOX/.verdict/state/$PR_BUNDLE"

if [ -f "$RECIPE" ]; then
  good "docs/ci-recipe.md exists"
else
  bad "docs/ci-recipe.md missing"
fi
for anchor in \
  "setup-verdict" "verdict fetch" "review.json" "verdict post" \
  "gate --max-severity" "ready --check" "branch protection" "permissions" "40-hex" \
  "verdict run <repo> <pr> --agent" "VERDICT_AGENT" \
  "no-review-artifact" "stale-review-artifact" \
  "no network call of its own" "never proxies your key"; do
  if grep -q -i -F -- "$anchor" "$RECIPE" 2>/dev/null; then
    good "recipe page names $anchor"
  else
    bad "recipe page misses $anchor"
  fi
done

if [ -f "$WORKFLOW" ]; then
  good "examples/verdict-review.yml exists"
else
  bad "examples/verdict-review.yml missing"
fi
for doc in README.md docs/manual.md docs/ci-recipe.md; do
  assert_file_grep "required check name in $doc" "$EVAL_ROOT/$doc" \
    '`review + merge gate`' "-F"
done
assert_file_grep "example names the required check" \
  "$EVAL_ROOT/examples/verdict-review.yml" '    name: review + merge gate' "-Fx"

uses_total="$(grep -c -E '^[[:space:]-]*uses:' "$WORKFLOW" 2>/dev/null || true)"
uses_pinned="$(grep -c -E 'uses:[^#]*@[0-9a-f]{40}([[:space:]]|$)' "$WORKFLOW" 2>/dev/null || true)"
case "$uses_total" in ''|0) uses_total=0;; esac
case "$uses_pinned" in ''|0) uses_pinned=0;; esac
if [ "$uses_total" -ge 1 ] && [ "$uses_pinned" = "$uses_total" ]; then
  good "workflow pins all $uses_total uses: entries by full SHA"
else
  bad "workflow has $uses_total uses: entries but only $uses_pinned pinned by full SHA"
fi
assert_stream_nogrep "workflow floats on no moving tag" "$WORKFLOW" 'uses:[^#]*@(v[0-9]|latest|main|master)' "-E"
for anchor in "setup-verdict" "verdict fetch" "verdict post" "verdict report" "verdict ready" \
  "verdict gate" "--max-severity" "--check"; do
  if grep -q -F -- "$anchor" "$WORKFLOW" 2>/dev/null; then
    good "workflow runs $anchor"
  else
    bad "workflow misses $anchor"
  fi
done

# The regression guard the slice exists for: the step is a real launcher, and
# the prose that told the operator to wire it themselves is gone for good.
assert_file_grep "the workflow still has its Agent review step" "$WORKFLOW" \
  "- name: Agent review" "-F"
assert_file_nogrep "the workflow never ships the placeholder agent step" "$WORKFLOW" \
  "wire your agent CLI here" "-F"
if python3 - "$WORKFLOW" <<'PYTEST'
import re
import sys
from pathlib import Path
text = Path(sys.argv[1]).read_text()
inputs = text.split("inputs:\n", 1)[1].split("outputs:\n", 1)[0]
declared = set(re.findall(r"^  ([a-z-]+):$", inputs, re.M))
used = set(re.findall(r"inputs\.([a-z-]+)", text))
assert declared == used, f"Action inputs drift: declared={sorted(declared)}, used={sorted(used)}"
PYTEST
then
  good "Action input declarations match the pipeline bindings"
else
  bad "Action input declarations drift from pipeline bindings"
fi

if python3 - "$WORKFLOW" <<'PYORDER'
import sys
from pathlib import Path
text = Path(sys.argv[1]).read_text()
assert text.index('verdict fetch ') < text.index('verdict ready ') < text.index('verdict run '), "fetch must precede readiness, and readiness must precede agent spend"
PYORDER
then
  good "fetch precedes readiness before agent spend"
else
  bad "fetch must precede readiness before agent spend"
fi

VALIDATE="$EVAL_SANDBOX/validate-inputs.sh"
awk '
  /^    - name: / { want = (index($0, "Validate inputs") > 0) }
  want && /^      run: \|$/ { body = 1; next }
  body && /^    - name: / { exit }
  body { sub(/^        /, ""); print }
' "$WORKFLOW" > "$VALIDATE"
for opt_in in false true; do
  VERSION=1.2.3 AGENT=claude REPOSITORY=acme/app PR=42 TOKEN=fake \
    ALLOW_AGENT_SHELL="$opt_in" ALLOW_AGENT_TOOLING="$opt_in" \
    bash -e "$VALIDATE" || bad "Action rejects valid explicit inputs (opt-ins $opt_in)"
done
for invalid in VERSION=latest AGENT=unknown REPOSITORY=bad PR=zero TOKEN= ALLOW_AGENT_SHELL=yes ALLOW_AGENT_SHELL= \
  ALLOW_AGENT_TOOLING=yes ALLOW_AGENT_TOOLING=; do
  if env VERSION=1.2.3 AGENT=claude REPOSITORY=acme/app PR=42 TOKEN=fake ALLOW_AGENT_SHELL=false \
    ALLOW_AGENT_TOOLING=false "$invalid" bash -e "$VALIDATE"; then
    bad "Action accepted invalid input $invalid"
  else
    good "Action rejects invalid input $invalid"
  fi
done

EXAMPLE="$EVAL_ROOT/examples/verdict-review.yml"
assert_file_grep "example calls the root Action" "$EXAMPLE" \
  'uses: stainless-code/verdict@[0-9a-f]{40} ' "-E"
for mapping in \
  'repository: ${{ github.repository }}' \
  'pull-request: ${{ github.event.pull_request.number }}' \
  'github-token: ${{ secrets.GITHUB_TOKEN }}' \
  'agent: claude' \
  'anthropic-api-key: ${{ secrets.ANTHROPIC_API_KEY }}'; do
  assert_file_grep "example passes $mapping" "$EXAMPLE" "$mapping" "-F"
done
assert_file_nogrep "example delegates pipeline commands to Action" "$EXAMPLE" 'verdict run' "-F"

# agent_step_body prints the Agent review step's `run:` script, dedented, so
# the case executes the shipped body instead of a copy of it.
agent_step_body() {
  awk '
    /^    - name: / { want = (index($0, "Agent review") > 0); next }
    want && /^      run: \|$/ { body = 1; next }
    body && /^    - name: / { exit }
    body && /^      [a-z]/ { exit }
    body { sub(/^        /, ""); print }
  ' "$WORKFLOW"
}

# agent_step_env prints the step's `env:` mapping as KEY=VALUE lines. A GitHub
# expression becomes a placeholder: the case never holds a real credential.
agent_step_env() {
  awk -v resolve="${1:-true}" '
    /^    - name: / { want = (index($0, "Agent review") > 0); next }
    want && /^      env:$/ { env = 1; next }
    env && /^      [a-z]/ { env = 0 }
    env && /^        [A-Za-z_][A-Za-z0-9_]*:/ {
      line = $0
      sub(/^ +/, "", line)
      key = line
      sub(/:.*$/, "", key)
      value = line
      sub(/^[^:]*: */, "", value)
      if (resolve == "false") { print key "=" value; next }
      if (key == "VERDICT_AGENT") value = "claude"
      else if (key == "VERDICT_PR") value = "4242"
      else if (key == "VERDICT_REPOSITORY") value = "acme/app"
      else if (key == "VERDICT_ALLOW_AGENT_SHELL") value = "false"
      else if (key == "VERDICT_ALLOW_AGENT_TOOLING") value = "false"
      else if (value ~ /^\$\{\{/) value = "eval-placeholder"
      print key "=" value
    }
  ' "$WORKFLOW"
}

STEPBODY="$EVAL_SANDBOX/agent-step.sh"
STEPONELINE="$EVAL_SANDBOX/agent-step.oneline"
STEPSH="$EVAL_SANDBOX/agent-step.run.sh"
STEPENV="$EVAL_SANDBOX/agent-step.env"
agent_step_body >"$STEPBODY"
if [ -s "$STEPBODY" ] && grep -q -F 'verdict' "$STEPBODY"; then
  good "the Agent review step has a runnable run: body"
else
  bail "the workflow lost its Agent review step (or its run: body): no command to grade"
fi
tr '\n' ' ' <"$STEPBODY" | tr -s ' ' >"$STEPONELINE"
assert_file_grep "the agent step invokes verdict run --agent" "$STEPONELINE" \
  'verdict run .* --agent' "-E"
assert_file_grep "the agent step reads the one configured agent variable" "$STEPONELINE" \
  '--agent "$VERDICT_AGENT"' "-F"

# The step body is executed the way GitHub runs a bash `run:` block, with the
# workflow's own env block sourced and the PR expression bound to a produced
# bundle name. A leftover expression is a loud failure, never a shell accident.
sed -e 's/\${{ github\.event\.pull_request\.number }}/'"$PR_BUNDLE"'/g' \
  "$STEPBODY" >"$STEPSH"
if grep -q -F '${{' "$STEPSH"; then
  bail "the agent step carries a GitHub expression this case cannot expand: $(grep -F -m1 '${{' "$STEPSH")"
fi
STEPRAW="$EVAL_SANDBOX/agent-step.raw.env"
agent_step_env false >"$STEPRAW"
for binding in \
  'VERDICT_AGENT=${{ inputs.agent }}' \
  'VERDICT_REPOSITORY=${{ inputs.repository }}' \
  'VERDICT_PR=${{ inputs.pull-request }}' \
  'VERDICT_ALLOW_AGENT_SHELL=${{ inputs.allow-agent-shell }}' \
  'VERDICT_ALLOW_AGENT_TOOLING=${{ inputs.allow-agent-tooling }}'; do
  assert_file_grep "agent step input binding $binding" "$STEPRAW" "$binding" "-Fx"
done
# Each opt-in reaches `run` only when the caller wrote true: a recording stub
# stands in for verdict, so the step's own argv is what gets graded.
for input in allow-agent-shell allow-agent-tooling; do
  assert_eq "$input is off unless the caller turns it on" 'default: "false"' \
    "$(awk -v name="  $input:" '
      $0 == name { want = 1; next }
      want && /^    default:/ { sub(/^ +/, ""); print; exit }
      want && !/^    / { exit }
    ' "$WORKFLOW")"
done
OPTBIN="$SANDBOX/optin-bin"
OPTLOG="$EVAL_SANDBOX/optin-argv.log"
mkdir -p "$OPTBIN"
printf '#!/bin/sh\nprintf "%%s\\n" "$@" >"$OPT_LOG"\n' >"$OPTBIN/verdict"
chmod +x "$OPTBIN/verdict"
for shell_in in false true; do
  for tooling_in in false true; do
    : >"$OPTLOG"
    OPT_LOG="$OPTLOG" PATH="$OPTBIN:$PATH" VERDICT_AGENT=cursor VERDICT_REPOSITORY=acme/app \
      VERDICT_PR="$PR_BUNDLE" VERDICT_ALLOW_AGENT_SHELL="$shell_in" \
      VERDICT_ALLOW_AGENT_TOOLING="$tooling_in" bash -eo pipefail "$STEPSH" ||
      bad "the agent step fails with shell $shell_in and tooling $tooling_in"
    for pair in "shell:$shell_in" "tooling:$tooling_in"; do
      want=0
      [ "${pair#*:}" = false ] || want=1
      assert_eq "shell $shell_in, tooling $tooling_in passes --allow-agent-${pair%:*} $want time(s)" \
        "$want" "$(grep -c -x -- "--allow-agent-${pair%:*}" "$OPTLOG" || true)"
    done
  done
done
agent_step_env >"$STEPENV"
# The agent gets the diff and its own model key, never the workflow's write
# token: GH_TOKEN is scoped to the steps that call gh.
assert_file_nogrep "the Agent review step never receives the workflow token" \
  "$STEPENV" "GH_TOKEN=eval-placeholder" "-F"
assert_stream_nogrep "the job sets no job-level GH_TOKEN for the agent to inherit" \
  "$WORKFLOW" '^ {6}GH_TOKEN:' "-E"
set -a
# shellcheck disable=SC1090 # generated from the workflow's own env: block
. "$STEPENV"
set +a
case "${VERDICT_AGENT:-}" in
  claude|codex|cursor|opencode)
    good "the recipe's VERDICT_AGENT is a shipped run --agent name ($VERDICT_AGENT)" ;;
  *)
    bad "the recipe's VERDICT_AGENT is '${VERDICT_AGENT:-}', not one of claude|codex|cursor|opencode" ;;
esac
if [ -f "$STUB_SRC" ]; then
  good "the committed stub agent exists"
else
  bail "the committed stub agent is missing: $STUB_SRC"
fi
AGENTBIN="$SANDBOX/agentbin"
VERDICTBIN="$SANDBOX/verdictbin"
mkdir -p "$AGENTBIN" "$VERDICTBIN"
for bin in claude codex cursor-agent opencode; do
  cp "$STUB_SRC" "$AGENTBIN/$bin"
  chmod +x "$AGENTBIN/$bin"
done
# The recipe calls the installed `verdict` (setup-verdict puts it on PATH), so
# the case shims that name onto the binary under test. EVAL_CLI may be relative,
# and a symlink target resolves against the link's own directory.
EVAL_CLI_ABS="$(cd "$(dirname "$EVAL_CLI")" && pwd)/$(basename "$EVAL_CLI")"
ln -sf "$EVAL_CLI_ABS" "$VERDICTBIN/verdict"
SKILLSTEP="$EVAL_SANDBOX/install-skill.sh"
awk '
  /^    - name: / { want = (index($0, "Install the review skill") > 0) }
  want && /^      run: \|$/ { body = 1; next }
  body && /^    - name: / { exit }
  body { sub(/^        /, ""); print }
' "$WORKFLOW" > "$SKILLSTEP"
if python3 - "$WORKFLOW" <<'PYSKILL'
import sys
from pathlib import Path
text = Path(sys.argv[1]).read_text()
start = text.index('    - name: Install the review skill')
end = text.index('    - name:', start + 1)
step = text[start:end]
assert '        VERDICT_AGENT: ${{ inputs.agent }}\n' in step
assert text.index('    - name: Install verdict') < start < text.index('    - name: Fetch the PR bundle')
PYSKILL
then
  good "skill installation uses the agent input after installing verdict"
else
  bad "skill installation must bind the agent input after installing verdict"
fi
SKILLHOME="$EVAL_SANDBOX/skill-home"
mkdir -p "$SKILLHOME"
if HOME="$SKILLHOME" USERPROFILE="$SKILLHOME" PATH="$VERDICTBIN:$PATH" \
  VERDICT_AGENT=claude bash -eo pipefail "$SKILLSTEP" >"$EVAL_OUT" 2>"$EVAL_ERR"; then
  assert_file_grep "Action installs the review skill before agent spend" \
    "$SKILLHOME/.claude/skills/verdict/SKILL.md" 'verdict' "-F"
else
  bad "Action review skill installation failed"
fi

# Every review launch runs in the OS review sandbox, which lets the agent
# write only its snapshot, its private TMPDIR, and its own data paths: the
# stub's argv log lives in claude's debug directory, relocated into the
# sandbox by CLAUDE_CONFIG_DIR so the case never touches the real ~/.claude.
export CLAUDE_CONFIG_DIR="$SANDBOX/claude-state"
mkdir -p "$CLAUDE_CONFIG_DIR/debug"
export STUB_AGENT_LOG="$CLAUDE_CONFIG_DIR/debug/agent-argv.log"

# runs the extracted step with the stub agent, the verdict shim, and the stub
# gh ahead of the system PATH, from the sandbox repo root.
run_recipe_step() {
  set +e
  (
    cd "$EVAL_SANDBOX" || exit 99
    PATH="$AGENTBIN:$VERDICTBIN:$EVAL_STUBBIN:$PATH" GITHUB_REPOSITORY=acme/app \
      bash -eo pipefail "$STEPSH" >"$EVAL_OUT" 2>"$EVAL_ERR"
  )
  # shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit in the caller
  EVAL_STATUS=$?
  set -e
  return 0
}

recipe_spawns() {
  if [ -f "$STUB_AGENT_LOG" ]; then
    grep -c '^cwd=' "$STUB_AGENT_LOG" 2>/dev/null || true
  else
    printf '0'
  fi
}

gh_calls() {
  if [ -f "$EVAL_STUBLOG" ]; then
    grep -c 'stub-gh' "$EVAL_STUBLOG" 2>/dev/null || true
  else
    printf '0'
  fi
}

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
  git config user.email "recipe@example.com"
  git config user.name "recipe case"
  printf 'top\nold line\nbottom\n' > notes.txt
  git add notes.txt
  git commit -qm base 2>/dev/null || true
  printf 'top\nnew line\nbottom\n' > notes.txt
)

# --- the shipped step, executed offline against a produced PR bundle --------
# One PR bundle named after the number the expression binds to, built by the
# real producer so `run` sees the artifact a fetch writes.
eval_mk_bundle "$PR_BUNDLE"
gh_before="$(gh_calls)"

export STUB_AGENT_MODE=write
run_recipe_step
assert_exit "the shipped agent step exits 0 when the agent writes a review" 0
assert_json_field "the step's coordinator wrote the aggregate review artifact" "2" \
  '.schema_version' "$PR_DIR/review.json"
assert_json_field "the step's launcher recorded the configured agent" "$VERDICT_AGENT" \
  '.agent' "$PR_DIR/x-finder-1/launcher.json"
assert_file_grep "the directive named the artifact the agent wrote" "$STUB_AGENT_LOG" \
  "^arg\\[[0-9]+\\]=.*Write .*x-finder-1/review.json FIRST with " "-E"
assert_file_nogrep "the agent never ran in the repository root" "$STUB_AGENT_LOG" "cwd=$SANDBOX" "-Fx"
assert_file_grep "the agent ran in a review snapshot" "$STUB_AGENT_LOG" '^cwd=.*/verdict-snapshot-[^/]*/[^/]*$'

# An earlier run's artifact is not a fresh review: the step must fail.
touch -t 202001010000 "$PR_DIR/review.json"
export STUB_AGENT_MODE=stale
run_recipe_step
assert_exit "the step fails on an artifact that predates the launch" 1
assert_json_field "both stale finders remain failed" "2" \
  '[.failures[] | select(.code == "stale-review-artifact")] | length' "$PR_DIR/launcher.json"

# An agent that writes nothing must fail the job, not reach `post`.
rm -f "$PR_DIR/review.json"
export STUB_AGENT_MODE=none
run_recipe_step
assert_exit "the step fails when the agent writes no review" 1
assert_json_field "both missing artifacts remain failed" "2" \
  '[.failures[] | select(.code == "no-review-artifact")] | length' "$PR_DIR/launcher.json"
assert_eq "three topology legs launch four, four, then two processes" "10" "$(recipe_spawns)"
assert_eq "the shipped agent step made zero host calls" "$gh_before" "$(gh_calls)"
unset STUB_AGENT_MODE ANTHROPIC_API_KEY VERDICT_AGENT

# --- the readiness pre-check, executed: a head-current repository reaches the agent
# A fresh fetch carries no check outcome, so a repository that requires
# head-current is held back only by a check the review itself supplies. The
# pre-check guards the agent step, so it must let that pull request through and
# still stop one the author or the host owns. The shipped steps run in order
# against a stub gh that answers the three readiness reads.
precheck_body() {
  awk '
    /^    - name: / { if (body) exit; want = (index($0, "Readiness pre-check") > 0); next }
    want && /^      run: \|$/ { body = 1; next }
    body { sub(/^        /, ""); print }
  ' "$WORKFLOW"
}
PRECHECKSH="$EVAL_SANDBOX/precheck-step.run.sh"
precheck_body >"$PRECHECKSH"
if grep -q -F 'verdict ready' "$PRECHECKSH"; then
  good "the Action has a runnable readiness pre-check body"
else
  bail "the Action lost its readiness pre-check body: nothing to grade"
fi
GH_SAVED="$EVAL_SANDBOX/gh-stub-precheck-orig"
cp "$EVAL_STUBBIN/gh" "$GH_SAVED"
cat >"$EVAL_STUBBIN/gh" <<'EOF'
#!/usr/bin/env bash
echo "stub-gh $*" >> "${EVAL_STUBLOG:-/dev/null}"
draft=false
[ ! -e "${EVAL_DRAFT_FLAG:-}" ] || draft=true
case "$*" in
  *"isDraft,mergeable,mergeStateStatus,body,state,headRefOid"*)
    printf '{"isDraft":%s,"mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","body":"A long enough description for the readiness check to pass without a blocker.","state":"OPEN","headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}' "$draft" ;;
  *"pr checks"*) printf '%s' '[]' ;;
  *"graphql"*) printf '%s' '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}' ;;
  *) echo "unhandled gh call ($*)" >> "${EVAL_STUBLOG:-/dev/null}"
     echo "recipe-eval: unhandled gh call ($*)" >&2
     exit 1 ;;
esac
EOF
chmod +x "$EVAL_STUBBIN/gh"
export EVAL_DRAFT_FLAG="$EVAL_SANDBOX/draft.flag"
rm -f "$EVAL_DRAFT_FLAG"

PR_HC=4343
mkdir -p "$EVAL_SANDBOX/.verdict"
printf '%s\n' '{"schema_version":"1","requirements":{"require_checks":["head-current"]}}' \
  >"$EVAL_SANDBOX/.verdict/config.json"
eval_mk_bundle "$PR_HC"
# The capture is pinned into the bundle: later cases must not inherit it.
rm -f "$EVAL_SANDBOX/.verdict/config.json"
printf '[]' >"$EVAL_SANDBOX/.verdict/state/$PR_HC/findings.json"

run_review ready acme/app "$PR_HC" --check --json
assert_exit "a head-current repository passes the pre-check on a clean pull request" 0
assert_json_field "the readiness answer is not full readiness" false '.data.ready'
assert_json_field "the only blocker is the check the review supplies" compliance-pending '.data.blockers | map(.kind) | join(",")'
assert_json_field "the recommendation is review" review '.data.recommendation'

# precheck_then_agent runs the Action's own pre-check body, then its agent step,
# the way a failing step stops the job: the agent step only runs on a pass.
precheck_then_agent() {
  set +e
  (
    cd "$EVAL_SANDBOX" || exit 99
    PATH="$AGENTBIN:$VERDICTBIN:$EVAL_STUBBIN:$PATH" GITHUB_REPOSITORY=acme/app \
      VERDICT_REPOSITORY=acme/app VERDICT_PR="$PR_HC" VERDICT_AGENT=claude \
      VERDICT_ALLOW_AGENT_SHELL=false VERDICT_ALLOW_AGENT_TOOLING=false \
      bash -c 'bash -eo pipefail "$1" && bash -eo pipefail "$2"' _ "$PRECHECKSH" "$STEPSH" \
      >"$EVAL_OUT" 2>"$EVAL_ERR"
  )
  # shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit in the caller
  EVAL_STATUS=$?
  set -e
  return 0
}

spawns_before="$(recipe_spawns)"
export STUB_AGENT_MODE=write
precheck_then_agent
assert_exit "the pre-check passes and the agent step runs on a head-current repository" 0
assert_json_field "the agent step wrote the review the pre-check let through" "2" \
  '.schema_version' "$EVAL_SANDBOX/.verdict/state/$PR_HC/review.json"
if [ "$(recipe_spawns)" -gt "$spawns_before" ]; then
  good "the agent was launched after the pre-check"
else
  bad "the pre-check stopped a head-current repository before the agent"
fi

# The other direction: a draft pull request still stops the job before the
# agent, with the same head-current requirement beside it.
touch "$EVAL_DRAFT_FLAG"
spawns_before="$(recipe_spawns)"
precheck_then_agent
assert_exit "a draft pull request still fails the pre-check" 1
assert_eq "no agent is launched past a failing pre-check" "$spawns_before" "$(recipe_spawns)"
rm -f "$EVAL_DRAFT_FLAG"
cp "$GH_SAVED" "$EVAL_STUBBIN/gh"
unset STUB_AGENT_MODE EVAL_DRAFT_FLAG
rm -rf "$EVAL_SANDBOX/.verdict/state/$PR_HC"

# --- the promised mechanics still work in a scratch repo --------------------
gate_body='{"schema_version":"1","summary":"Recipe gate review, one note.","findings":[{"path":"notes.txt","line":2,"side":"RIGHT","claim":"RECIPEBODY","quote":"another line","confidence":"high","rigor":"walked","severity":"RECIPESEV"}]}'
run_review fetch-local acme/app gatecrit
printf '%s' "$gate_body" | sed 's/RECIPEBODY/Critical: verify this line./; s/RECIPESEV/critical/' \
 | eval_write_review_at "$EVAL_SANDBOX/.verdict/state/local-gatecrit/review.json"
run_review record acme/app local-gatecrit --json
if [ "$EVAL_STATUS" -ne 0 ]; then
  bad "record exits $EVAL_STATUS on the critical review"
else
  good "record merges the critical review"
fi
run_review gate acme/app local-gatecrit --max-severity critical --coverage warn
if [ "$EVAL_STATUS" -eq 1 ] \
  && grep -q "gate: FAIL" "$EVAL_OUT"; then
  good "gate --max-severity critical fails the gate on the open critical (exit 1)"
else
  bad "red gate exits $EVAL_STATUS: $(head -c 200 "$EVAL_OUT")"
fi
(
  cd "$EVAL_SANDBOX" || exit 99
  git checkout -q -- notes.txt 2>/dev/null || true
  printf 'top\nanother line\nbottom\n' > notes.txt
)
run_review fetch-local acme/app gateok
printf '%s' "$gate_body" | sed 's/RECIPEBODY/Nit: clarify this line./; s/RECIPESEV/informational/' \
 | eval_write_review_at "$EVAL_SANDBOX/.verdict/state/local-gateok/review.json"
run_review record acme/app local-gateok --json
if [ "$EVAL_STATUS" -ne 0 ]; then
  bad "record exits $EVAL_STATUS on the informational review"
else
  good "record merges the informational review"
fi
run_review gate acme/app local-gateok --max-severity critical --coverage warn
if [ "$EVAL_STATUS" -eq 0 ] \
  && grep -q "gate: PASS" "$EVAL_OUT"; then
  good "gate --max-severity critical passes the gate with no critical findings (exit 0)"
else
  bad "green gate exits $EVAL_STATUS: $(head -c 200 "$EVAL_OUT")"
fi

(
  cd "$EVAL_SANDBOX" || exit 99
  git checkout -q -- notes.txt 2>/dev/null || true
)
rm -rf "$EVAL_SANDBOX/.verdict" "$EVAL_SANDBOX/xdg-empty"
unset XDG_CONFIG_HOME || true

eval_end

#!/usr/bin/env bash
# Runs the workflow `init --ci github` writes, step by step, as a runner does:
# each step's own run body under its own env, with the built binary, a stub
# agent and a stubbed host. CI also runs this case on runners it prepared in no
# way, with EVAL_PREPARE_RUNNER=1, so the sandbox step may change them; with
# EVAL_RUNNER_IS_BARE=1 bubblewrap must not work before that step.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

WORK="$(cd "$EVAL_SANDBOX" && pwd)"
REPO="$WORK/repo"
BIN="$WORK/bin"
STEPS="$WORK/steps"
export HOME="$WORK/home"
export CLAUDE_CONFIG_DIR="$WORK/claude-state"
export STUB_AGENT_LOG="$CLAUDE_CONFIG_DIR/debug/agent-argv.log"
mkdir -p "$REPO" "$BIN" "$STEPS" "$HOME" "$CLAUDE_CONFIG_DIR/debug"

SANDBOX_STEP="Prepare the review sandbox (Linux runners)"
if [ "${EVAL_PREPARE_RUNNER:-}" != 1 ]; then
  # Off a throwaway runner the step may look, and change nothing.
  for tool in sudo apt-get apparmor_parser sysctl; do
    printf '#!/bin/sh\necho "%s is off limits here" >&2\nexit 64\n' "$tool" >"$BIN/$tool"
  done
fi
if [ "${EVAL_RUNNER_IS_BARE:-}" = 1 ] && bwrap --ro-bind / / --dev /dev --proc /proc --unshare-pid --cap-drop ALL --unshare-net true 2>/dev/null; then
  bail "this runner already has a working bubblewrap, so it cannot prove the step that prepares one"
fi
restriction() { cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || echo none; }
RESTRICTION="$(restriction)"
ln -s "$EVAL_CLI" "$BIN/verdict"
# The gate asks for attested coverage, which a review writes and the shared stub leaves out.
sed 's/"receipts":\[{/"coverage":[{"file":"notes.txt","ranges":"all"}],&/' \
  "$EVAL_ROOT/evals/fixtures/run-agent/agent-stub.sh" >"$BIN/claude"
chmod +x "$BIN"/*

git -C "$REPO" init -q -b main
git -C "$REPO" config user.email runner@example.com
git -C "$REPO" config user.name 'runner eval'
printf 'one\nold line\nthree\n' >"$REPO/notes.txt"
git -C "$REPO" add notes.txt
git -C "$REPO" commit -qm base
BASE_SHA="$(git -C "$REPO" rev-parse HEAD)"
printf 'one\nnew line\nthree\n' >"$REPO/notes.txt"
git -C "$REPO" commit -qam head
HEAD_SHA="$(git -C "$REPO" rev-parse HEAD)"
export BASE_SHA HEAD_SHA
FIXTURE="$WORK/host"
mkdir -p "$FIXTURE"
export FIXTURE
git -C "$REPO" diff "$BASE_SHA" "$HEAD_SHA" >"$FIXTURE/full.diff"

cat >"$BIN/gh" <<'STUB'
#!/usr/bin/env bash
if [ "${1:-}" = api ] && [ "${2:-}" = --hostname ] && [ "${3:-}" = github.com ]; then set -- api "${@:4}"; fi
echo "gh $*" >>"$FIXTURE/calls.log"
case "$*" in
  "pr view 42 --repo acme/app --json "*)
    jq -n '{number: 42, title: "Rename a line", state: "OPEN", isDraft: false, author: {login: "someone"},
      body: "A long enough description for the readiness check to pass without a blocker.",
      baseRefName: "main", headRefName: "topic", baseRefOid: env.BASE_SHA, headRefOid: env.HEAD_SHA,
      additions: 1, deletions: 1, changedFiles: 1, files: [{path: "notes.txt", additions: 1, deletions: 1}],
      labels: [], url: "https://github.com/acme/app/pull/42", mergeable: "MERGEABLE", mergeStateStatus: "CLEAN"}' ;;
  "pr diff 42 --repo acme/app"*) cat "$FIXTURE/full.diff" ;;
  "pr checks 42 "*) printf '[]' ;;
  "api repos/acme/app/pulls/42/reviews --paginate" | "api repos/acme/app/pulls/42/comments --paginate") printf '[]' ;;
  "api repos/acme/app/pulls/42 --jq .head.sha") printf '%s' "$HEAD_SHA" ;;
  "api graphql "*closingIssuesReferences*)
    cat "$FIXTURE/closing.json" ;;
  "api repos/acme/app/issues/12"*) cat "$FIXTURE/issue.json" ;;
  "api graphql "*)
    printf '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}' ;;
  "api repos/acme/app/pulls/42/reviews --method POST "*)
    cat >"$FIXTURE/posted.json"
    printf '{"id":101,"state":"COMMENTED","html_url":"https://example.invalid/r/101","submitted_at":"2026-01-01T00:00:00Z"}' ;;
  *)
    echo "gh stub: no answer registered for: $*" >&2
    echo "UNREGISTERED $*" >>"$FIXTURE/calls.log"
    exit 64 ;;
esac
STUB
chmod +x "$BIN/gh"
export PATH="$BIN:$PATH"

(cd "$REPO" && verdict init --ci github --print) >"$WORK/workflow.yml"
awk -v dir="$STEPS" '
  /^      - name: / { n++; f = sprintf("%s/%02d", dir, n); mode = ""
    name = $0; sub(/^      - name: /, "", name); print name > (f ".name"); next }
  /^        uses: / { print $2 > (f ".uses"); mode = ""; next }
  /^        env:$/ { mode = "env"; next }
  /^        run: \|$/ { mode = "run"; next }
  /^        [a-z]/ { mode = ""; next }
  mode == "env" { line = $0; sub(/^ +/, "", line); print line > (f ".env"); next }
  mode == "run" { line = $0; sub(/^          /, "", line); print line > (f ".run") }
' "$WORK/workflow.yml"

value_of() {
  case "$1" in
    '${{ github.repository }}') echo acme/app ;;
    '${{ github.event.pull_request.number }}') echo 42 ;;
    '${{ vars.VERDICT_MODEL }}' | '""') echo ;;
    '${{ secrets.GITHUB_TOKEN }}' | '${{ secrets.ANTHROPIC_API_KEY }}') echo stub-value ;;
    '${{'*) echo "UNKNOWN $1" ;;
    *) echo "$1" ;;
  esac
}

run_steps() { # gate-exit: every step runs in order, as long as the one before ended with 0
  ran=""
  for file in "$STEPS"/*.name; do
    step="${file%.name}"
    name="$(cat "$file")"
    if [ -f "$step.uses" ]; then
      case "$(cat "$step.uses")" in
        actions/checkout@* | stainless-code/verdict/setup-verdict@*) continue ;;
        *) bail "$name uses an action this case does not stand in for" ;;
      esac
    fi
    vars=()
    while IFS= read -r line; do
      [ -z "$line" ] || vars+=("${line%%: *}=$(value_of "${line#*: }")")
    done < <(cat "$step.env" 2>/dev/null)
    case "${vars[*]-}" in *"=UNKNOWN "*) bail "$name uses an expression this case does not know: ${vars[*]}" ;; esac
    EVAL_STATUS=0
    (cd "$REPO" && env ${vars[@]+"${vars[@]}"} bash --noprofile --norc -eo pipefail "$step.run" </dev/null) \
      >"$EVAL_OUT" 2>"$EVAL_ERR" || EVAL_STATUS=$?
    want=0
    case "$name" in "Merge gate"*) want="$1" ;; esac
    assert_exit "$name" "$want"
    [ "$EVAL_STATUS" -eq "$want" ] || { grep UNREGISTERED "$FIXTURE/calls.log" || true; }
    [ "$EVAL_STATUS" -eq "$want" ] || bail "the generated workflow stops at: $name"
    ran="$ran|$name"
  done
}
echo '{"data":{"repository":{"pullRequest":{"closingIssuesReferences":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}' >"$FIXTURE/closing.json"
run_steps 0
assert_eq "every step with a run body ran" \
  "|Install the review skill|$SANDBOX_STEP|Fetch the PR bundle|Readiness pre-check (saves agent spend)|Agent review (verdict run --agent, your agent + your key)|Post the review|Review summary (advisory, never gates)|Merge gate (findings + freshness + coverage + live threads)" \
  "$ran"

if [ "$(uname -s)" = Linux ]; then
  EVAL_STATUS=0
  bwrap --ro-bind / / --dev /dev --proc /proc --unshare-pid --cap-drop ALL --unshare-net true 2>"$EVAL_ERR" || EVAL_STATUS=$?
  assert_exit "bubblewrap works on the runner after the sandbox step" 0
  assert_eq "the step left the kernel's restriction as it was" "$RESTRICTION" "$(restriction)"
fi
assert_eq "one review reached the host" 1 "$(grep -c '/reviews --method POST' "$FIXTURE/calls.log")"
assert_eq "it carries the finding" notes.txt "$(jq -r '.comments[0].path' "$FIXTURE/posted.json")"
assert_file_nogrep "every host call was one the case knows" "$FIXTURE/calls.log" '^UNREGISTERED'

# Two reviewers read an issue whose point the change does not meet. The job is
# red at the gate, and by then the pull request has the review that says why.
sed 's/"nodes":\[\]/"nodes":[{"number":12,"url":"https:\/\/github.com\/acme\/app\/issues\/12","repository":{"nameWithOwner":"acme\/app"}}]/' \
  "$FIXTURE/closing.json" >"$FIXTURE/linked.json" && mv "$FIXTURE/linked.json" "$FIXTURE/closing.json"
printf '{"number":12,"title":"Rename","html_url":"https://github.com/acme/app/issues/12","body":"- The line is gone","state":"open"}' >"$FIXTURE/issue.json"
cat >"$BIN/claude" <<'STUB'
#!/usr/bin/env bash
directive="${!#}"
artifact="${directive#*Write }"
printf '%s' '{"schema_version":"1","summary":"The line is still there.","findings":[],
  "spec_checks":[{"item":"The line is gone","status":"violated","evidence":{"path":"notes.txt","line":2,"quote":"new line"}}],
  "coverage":[{"file":"notes.txt","ranges":"all"}],
  "receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]}' >"${artifact%% FIRST with \{*}"
STUB
rm -rf "$REPO/.verdict/state" "$FIXTURE/posted.json"
: >"$FIXTURE/calls.log"
run_steps 1
assert_file_grep "the gate names the point" "$EVAL_OUT" '^gate: spec .* fail .*The line is gone'
assert_eq "the review reached the host before the gate" 1 "$(grep -c '/reviews --method POST' "$FIXTURE/calls.log")"
assert_eq "it is a comment" COMMENT "$(jq -r .event "$FIXTURE/posted.json")"
assert_eq "it says that the point is not met" true "$(jq '.body | contains("The line is gone")' "$FIXTURE/posted.json")"
assert_file_nogrep "every host call was one the case knows, again" "$FIXTURE/calls.log" '^UNREGISTERED'

eval_end

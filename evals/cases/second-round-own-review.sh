#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# A new commit can keep the hunk and every quoted line, so a review of the state
# before still fits the new diff. It must not count for it.
BIN="$EVAL_SANDBOX/bin"
HOST="$EVAL_SANDBOX/host"
REPO="$EVAL_SANDBOX/repo"
export HOST REPO
mkdir -p "$BIN" "$HOST" "$REPO"
ln -s "$EVAL_CLI" "$BIN/verdict"
cat >"$BIN/gh" <<'STUB'
#!/usr/bin/env bash
if [ "${1:-}" = api ] && [ "${2:-}" = --hostname ] && [ "${3:-}" = github.com ]; then set -- api "${@:4}"; fi
base="$(cat "$HOST/base")"
head="$(cat "$HOST/head")"
case "$*" in
  "pr view 42 --repo acme/app --json "*)
    jq -n --arg base "$base" --arg head "$head" '{number: 42, title: "Change a line", state: "OPEN", isDraft: false,
      author: {login: "someone"}, body: "", baseRefName: "main", headRefName: "topic", baseRefOid: $base,
      headRefOid: $head, additions: 2, deletions: 2, changedFiles: 1,
      files: [{path: "notes.txt", additions: 2, deletions: 2}], labels: [], url: "https://github.com/acme/app/pull/42"}' ;;
  "pr diff 42 --repo acme/app"*)
    [ ! -e "$HOST/no-diff" ] || exit 1
    if [ -e "$HOST/hang" ]; then
      touch "$HOST/hangs"
      sleep 60
    fi
    git -C "$REPO" diff "$base" "$head" ;;
  *) exit 64 ;;
esac
STUB
chmod +x "$BIN/gh"
export PATH="$BIN:$EVAL_STUBBIN:$PATH"

v() {
  set +e
  (cd "$REPO" && verdict "$@" </dev/null >"$EVAL_OUT" 2>"$EVAL_ERR")
  # shellcheck disable=SC2034 # EVAL_STATUS is read by assert_exit
  EVAL_STATUS=$?
  set -e
}

# state OPERATOR: the author's state, which differs in one sign only.
state() {
  printf 'one\nnew line\nif a %s b\n' "$1" >"$REPO/notes.txt"
  [ "$FORM" = pr ] || return 0
  git -C "$REPO" commit -qam "state $1"
  git -C "$REPO" rev-parse HEAD >"$HOST/head"
}

fetched() {
  if [ "$FORM" = local ]; then v fetch-local acme/app work --json; else v fetch acme/app 42 --json; fi
}

write_review() {
  jq -n --arg hunk "$(awk -F'\t' '$2 == "NEW" { print; exit }' "$BUNDLE/hunks.tsv")" '{schema_version: "1",
    summary: "Read every line, nothing to report.", findings: [], receipts: [{hunk: $hunk, quote: "new line"}],
    coverage: [{file: "notes.txt", ranges: "all"}]}' >"$BUNDLE/review.json"
}

git -C "$REPO" init -q -b main
git -C "$REPO" config user.email rounds@example.com
git -C "$REPO" config user.name 'rounds eval'
printf 'one\nold line\nif a\n' >"$REPO/notes.txt"
git -C "$REPO" add .
git -C "$REPO" commit -qm base
git -C "$REPO" rev-parse HEAD >"$HOST/base"

for FORM in local pr; do
  SLUG=local-work
  if [ "$FORM" = pr ]; then SLUG=42; fi
  BUNDLE="$REPO/.verdict/state/$SLUG"
  state '<'
  fetched
  assert_exit "$FORM: first fetch" 0
  write_review
  v record acme/app "$SLUG"
  assert_exit "$FORM: the review of the first state is recorded" 0

  before="$(cat "$BUNDLE/review.json")"
  fetched
  assert_exit "$FORM: the same state again" 0
  assert_eq "$FORM: the same state again keeps the review" "$before" "$(cat "$BUNDLE/review.json" 2>/dev/null)"

  state '>'
  fetched
  assert_exit "$FORM: fetch of the second state" 0
  assert_file_grep "$FORM: fetch says where the review of the first state is" "$EVAL_OUT" "x-superseded/" -F
  assert_eq "$FORM: it is still there" "$before" "$(cat "$BUNDLE"/x-superseded/*/review.json 2>/dev/null)"
  v record acme/app "$SLUG" --json
  assert_exit "$FORM: the review of the first state is none of the second" 1
  assert_refusal "$FORM: record" "missing-review-file"
  assert_file_grep "$FORM: record says where it is" "$EVAL_OUT" "x-superseded/" -F
  v gate acme/app "$SLUG" --max-severity important --live skip
  assert_exit "$FORM: gate says no" 1
  if [ "$FORM" = pr ]; then
    v post acme/app 42 --approve true --dry-run --json
    assert_exit "$FORM: no approval" 1
    assert_refusal "$FORM: post" "missing-review-file"
  fi

  write_review
  v record acme/app "$SLUG"
  assert_exit "$FORM: a review of the second state is recorded" 0
  v gate acme/app "$SLUG" --max-severity important --live skip
  assert_exit "$FORM: gate says yes to it" 0
done

# The host answers for the new head and then not for its diff.
state '<'
touch "$HOST/no-diff"
fetched
assert_exit "a fetch that breaks off" 1
v record acme/app 42 --json
assert_exit "leaves no review for a state nobody fetched" 1
rm "$HOST/no-diff"

# Verdict itself is killed between the new head and its diff.
fetched
assert_exit "a whole fetch after that" 0
write_review
state '>'
touch "$HOST/hang"
(cd "$REPO" && exec verdict fetch acme/app 42 >/dev/null 2>&1) &
fetching=$!
for _ in $(seq 300); do
  [ ! -e "$HOST/hangs" ] || break
  sleep 0.1
done
kill -9 "$fetching"
wait "$fetching" 2>/dev/null || true
rm "$HOST/hang"
v record acme/app 42 --json
assert_exit "a killed fetch leaves no review either" 1
assert_refusal "after a killed fetch" "missing-review-file"
assert_file_grep "after a killed fetch record says where the review is" "$EVAL_OUT" "x-superseded/" -F
fetched
assert_exit "the next fetch works" 0

eval_end

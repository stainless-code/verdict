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
FIELDS=number,title,body,baseRefName,headRefName,headRefOid,baseRefOid,author,labels,url,commits,files,additions,deletions,isDraft,reviewDecision,state
export HOST REPO FIELDS
mkdir -p "$BIN" "$HOST" "$REPO"
ln -s "$EVAL_CLI" "$BIN/verdict"
cat >"$BIN/gh" <<'STUB'
#!/usr/bin/env bash
if [ "${1:-}" = api ] && [ "${2:-}" = --hostname ] && [ "${3:-}" = github.com ]; then set -- api "${@:4}"; fi
base="$(cat "$HOST/base")"
head="$(cat "$HOST/head")"
case "$*" in
  "pr view 42 --repo acme/app --json $FIELDS" | "pr view 42 --repo acme/app --json files --jq "'.files[] | "\(.path) (+\(.additions)/-\(.deletions))"')
    jq -n --arg base "$base" --arg head "$head" '{number: 42, title: "Change a line", state: "OPEN", isDraft: false,
      author: {login: "someone"}, body: "", baseRefName: "main", headRefName: "topic", baseRefOid: $base,
      headRefOid: $head, additions: 2, deletions: 2, changedFiles: 1,
      files: [{path: "notes.txt", additions: 2, deletions: 2}], labels: [], url: "https://github.com/acme/app/pull/42"}' ;;
  "pr diff 42 --repo acme/app")
    [ ! -e "$HOST/no-diff" ] || exit 1
    if [ -e "$HOST/hang" ]; then
      touch "$HOST/hangs"
      sleep 60
    fi
    git -C "$REPO" diff "$base" "$head" ;;
  # What this host has no answer for, which a fetch gets along without.
  "api repos/acme/app/pulls/42/comments --paginate" | "api repos/acme/app/pulls/42/reviews --paginate" \
    | "api repos/acme/app/pulls/42 -H Accept: application/vnd.github.diff" \
    | "api graphql -F owner=acme -F name=app -F pr=42 -f query="*) exit 1 ;;
  *)
    printf '%s\n' "$*" >>"$HOST/unregistered"
    exit 64 ;;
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

# interrupt SIGNAL: a fetch that is stopped between the head and its diff.
interrupt() {
  rm -f "$HOST/hangs"
  touch "$HOST/hang"
  (cd "$REPO" && exec verdict fetch acme/app 42 >/dev/null 2>&1) &
  fetching=$!
  for _ in $(seq 300); do
    [ ! -e "$HOST/hangs" ] || break
    sleep 0.1
  done
  "${@:2}"
  kill "-$1" "$fetching"
  wait "$fetching" 2>/dev/null || true
  rm -f "$HOST/hang"
}

# back LABEL: after a fetch that did not finish, nothing counts, and the next
# whole one brings the good review of the same state back.
back() {
  v record acme/app "$SLUG" --json
  assert_exit "$1: nothing to record in between" 1
  fetched
  assert_exit "$1: the next fetch" 0
  assert_eq "$1: the review is back" "$good" "$(cat "$BUNDLE/review.json" 2>/dev/null)"
  v record acme/app "$SLUG"
  assert_exit "$1: and counts" 0
}

# The change stays as it is, and a fetch of it does not finish.
FORM=local SLUG=local-work BUNDLE="$REPO/.verdict/state/local-work"
state '=='
fetched
write_review
good="$(cat "$BUNDLE/review.json")"
v fetch-local acme/app work -- no/such/file
back "a mistyped path"
git -C "$REPO" checkout -q -- notes.txt

FORM=pr SLUG=42 BUNDLE="$REPO/.verdict/state/42"
state '<'
fetched
write_review
good="$(cat "$BUNDLE/review.json")"
touch "$HOST/no-diff"
fetched
assert_exit "a host that does not answer for the diff" 1
assert_file_grep "says that the review comes back" "$EVAL_OUT" "comes back with the next fetch of the same change" -F
rm "$HOST/no-diff"
back "a host that does not answer"
interrupt INT true
back "Ctrl+C"
interrupt KILL true
back "a killed fetch"

# What is written into a bundle that is not whole is about nothing.
interrupt KILL true
write_review
v record acme/app 42 --json
assert_exit "a review written after a killed fetch" 1
fetched
assert_eq "is not taken for the good one" "$good" "$(cat "$BUNDLE/review.json" 2>/dev/null)"

# A force-push away and back to the head that was reviewed.
first="$(cat "$HOST/head")"
state '>'
fetched
git -C "$REPO" rev-parse "$first" >"$HOST/head"
fetched
assert_eq "a force-push back brings the review of that head back" "$good" "$(cat "$BUNDLE/review.json" 2>/dev/null)"

during() {
  for verb in "record acme/app 42" "post acme/app 42 --approve true"; do
    # shellcheck disable=SC2086 # the words of the command
    v $verb --json
    assert_exit "$verb during a fetch" 1
    assert_refusal "$verb during a fetch" "store-busy"
    # shellcheck disable=SC2086 # the words of the command
    v $verb --dry-run --json
    assert_exit "$verb --dry-run during a fetch" 1
    assert_refusal "$verb --dry-run during a fetch, without the lock," "missing-bundle"
  done
}
interrupt KILL during
assert_eq "verdict asked the host nothing that this eval does not know" "" "$(cat "$HOST/unregistered" 2>/dev/null)"

eval_end

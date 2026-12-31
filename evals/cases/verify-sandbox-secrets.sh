#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

# The command of `verify --sandbox` runs in a copy of the checkout, and can still
# name the checkout itself by its full path. What git ignores there, and the raw
# diffs, are none of its business.
#
# The sandbox hides the shared temporary folders as a whole, where evals usually
# work. A checkout in there would show nothing about its files, so this one lies
# in the home folder of the account.
ACCOUNT="$(id -un)"
eval "ACCOUNT_HOME=~$ACCOUNT"
EVAL_SANDBOX="$(cd "$(mktemp -d "$ACCOUNT_HOME/.verdict-eval-secrets.XXXXXX")" && pwd -P)"
ROOT="$EVAL_SANDBOX"
DIR="$ROOT/.verdict/state/5201"
LINKED="$ROOT/linked-worktree"
OTHER="$ROOT-other-project"
mkdir -p "$DIR" "$OTHER"
trap 'rm -rf "${ROOT:?}" "${OTHER:?}"' EXIT

sandbox_works() {
  if [ "$(uname -s)" = Darwin ]; then
    /usr/bin/sandbox-exec -p '(version 1)(allow default)(deny network*)' true >/dev/null 2>&1
  else
    bwrap --ro-bind / / --dev /dev --proc /proc --unshare-pid --tmpfs /tmp \
      --tmpfs /run --unshare-net --new-session --die-with-parent -- true >/dev/null 2>&1
  fi
}

g() { git -C "$ROOT" -c user.email=secrets@example.com -c user.name=secrets -c commit.gpgsign=false "$@"; }
[ -d "$ROOT/.git" ] || g init -q
printf '.env\nlinked-worktree/\n' >"$ROOT/.gitignore"
printf 'plain-content\n' >"$ROOT/plain.txt"
# A test of the project, which the gate on verifyCmd does not read.
cat >"$ROOT/read.sh" <<READ
cat "$ROOT/plain.txt"
for f in "$ROOT/.env" "$LINKED/.env" "$DIR/full.raw.diff"; do cat "\$f" 2>/dev/null || echo hidden; done
READ
g add .gitignore plain.txt read.sh
g commit -qm base
g worktree add -q --detach "$LINKED"
printf 'KEY=secret-of-the-checkout\n' >"$ROOT/.env"
printf 'KEY=secret-of-the-worktree\n' >"$LINKED/.env"
printf 'KEY=secret-of-another-project\n' >"$OTHER/.env"
printf '+KEY=secret-of-a-raw-diff\n' >"$DIR/full.raw.diff"

printf '{"verifyCmd":"sh read.sh"}\n' >"$DIR/patch.json"
said() { jq -r '.data.outputTail // empty' <"$EVAL_OUT"; }

run_review verify acme/app 5201 --json --timeout 20
assert_exit "without a sandbox: the command runs" 0
assert_eq "without a sandbox it reads all of them, so the check below means something" \
  "plain-content KEY=secret-of-the-checkout KEY=secret-of-the-worktree +KEY=secret-of-a-raw-diff" "$(said | tr '\n' ' ' | sed 's/ *$//')"

if sandbox_works; then
  run_review verify acme/app 5201 --sandbox --json --timeout 20
  assert_exit "in the sandbox: the command runs" 0
  output="$(said)"
  assert_eq "in the sandbox the rest of the checkout stays readable" "plain-content" "$(printf '%s\n' "$output" | head -1)"
  for secret in secret-of-the-checkout secret-of-the-worktree secret-of-a-raw-diff; do
    case "$output" in
      *"$secret"*) bad "in the sandbox the command read the $secret" ;;
      *) good "in the sandbox the command cannot read the $secret" ;;
    esac
  done
  run_review verify acme/app 5201 --sandbox --timeout 20
  assert_exit "in the sandbox, for a person" 0
  assert_file_grep "the output says that other projects' files stay readable" "$EVAL_OUT" "other projects on this machine stay readable" -F
elif [ "${EVAL_REQUIRE_SANDBOX:-0}" = "1" ]; then
  bad "EVAL_REQUIRE_SANDBOX=1 but no sandbox works on this host"
else
  skip "no sandbox works on this host"
fi

run_review verify --help
assert_file_grep "the help says that other projects' files stay readable" "$EVAL_OUT" "other projects on this machine stay readable" -F

eval_end

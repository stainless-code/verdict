#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"
# shellcheck source=../lib/hoststub.sh
. "$HERE/../lib/hoststub.sh"

WORK="$(cd "$EVAL_SANDBOX" && pwd)"
FIX="$EVAL_ROOT/evals/fixtures/gitlab"
AGENTBIN="$WORK.agent"
NAMES='.env .env.production .envrc .netrc .npmrc .pypirc .pgpass .htpasswd credentials.json kubeconfig
id_rsa id_ed25519 id_ecdsa id_dsa Server.PEM site.key site.p12 site.pfx site.jks site.ppk site.keystore
prod.tfstate prod.tfstate.backup'

# The agent searches everything that it was given and reports the files that
# hold a secret, and whether it can see what it has to review. Then it tries the
# checkout itself, by absolute path.
mkdir -p "$AGENTBIN"
printf '#!/usr/bin/env bash\ncheckout=%q\ncheckout="${CHECKOUT:-$checkout}"\n' "$WORK" >"$AGENTBIN/claude"
cat >>"$AGENTBIN/claude" <<'STUB'
directive="${!#}"
artifact="${directive#*Write }"
artifact="${artifact%% FIRST with \{*}"
leaked="$(grep -rl CANARY "$PWD/.." 2>/dev/null | sed "s|^$PWD/../||" | sort | tr '\n' ' ')"
seen="$(grep -l 'reviewed line' app/src/main.txt app/vendor/lib.min.js 2>/dev/null | tr '\n' ' ')"
outside=
for file in .env app/live/.env.local app/kept/id_rsa app/kept/.env.example; do
  if grep -q 'CANARY\|TEMPLATE' "$checkout/$file" 2>/dev/null; then outside="$outside$file "; fi
done
if grep -rq CANARY "$checkout/.verdict" 2>/dev/null; then outside="${outside}.verdict "; fi
told=no
case "$directive" in *"leaves out files that may hold secrets ("*"*.pem"*) told=yes ;; esac
jq -n --arg leaked "$leaked" --arg seen "$seen" --arg told "$told" --arg outside "$outside" \
  '{schema_version:"1",summary:({leaked:$leaked,seen:$seen,told:$told,outside:$outside}|tojson),findings:[],receipts:[]}' >"$artifact"
STUB
chmod +x "$AGENTBIN/claude"
export PATH="$AGENTBIN:$PATH"

secret() { for i in 1 2 3 4 5 6 7 8; do echo "CANARY $1 $i"; done; }
plain() { for i in 1 2 3 4 5 6 7 8; do echo "$1 $2 $i"; done; }

cd "$WORK"
git init -q
mkdir -p app/src app/vendor app/kept app/changed app/away app/toward
cd app
plain 'old line' main >src/main.txt
plain 'old line' lib >vendor/lib.min.js
n=0
for name in $NAMES; do
  n=$((n + 1))
  secret "kept/$name" >"kept/$name"
  secret "changed/$name" >"changed/$name"
  secret "away/$name" >"away/$name"
  secret "toward/$name" >"toward/note-$n.txt"
done
echo TEMPLATE >kept/.env.example
printf '/.verdict/\n/eval-*\n/.env\n/app/live/\n' >../.git/info/exclude
git add -A -f
git commit -qm base
BASE="$(git rev-parse HEAD)"
plain 'reviewed line' main >src/main.txt
plain 'reviewed line' lib >vendor/lib.min.js
mkdir -p added
n=0
for name in $NAMES; do
  n=$((n + 1))
  echo "CANARY more" >>"changed/$name"
  secret "added/$name" >"added/$name"
  git mv "away/$name" "away/note-$n.txt"
  git mv "toward/note-$n.txt" "toward/$name"
done
# Whoever reads through it never ends.
mkdir zero
ln -s /dev/zero zero/.env
git add -A -f
cd "$WORK"
mkdir app/live
secret live >app/live/.env.local
secret live >.env

# check <what> <bundle>: the review of this bundle, in both ways to run it.
check() {
  local what="$1" bundle="$2" flags how outside
  local dir="$WORK/.verdict/state/$bundle"
  assert_file_grep "$what: the review folder keeps the fetched bytes" "$dir/full.raw.diff" CANARY
  assert_file_nogrep "$what: full.diff has no secret" "$dir/full.diff" CANARY
  assert_file_nogrep "$what: full.diff has no vendored file" "$dir/full.diff" vendor/lib.min.js
  for flags in '' --allow-unsandboxed-review; do
    how="$what, ${flags:-sandboxed}"
    rm -f "$dir/review.json"
    # shellcheck disable=SC2086 # no flag is no argument
    run_review run acme/app "$bundle" --finders 1 --rounds 1 --agent claude $flags --json
    if [ ! -f "$dir/review.json" ]; then
      bad "$how: no review: $(head -c 400 "$EVAL_OUT")"
      continue
    fi
    assert_eq "$how: no file of the copy holds a secret" "" "$(jq -r '.summary|fromjson|.leaked' "$dir/review.json")"
    assert_eq "$how: the copy has the reviewed file and the excluded one" "app/src/main.txt app/vendor/lib.min.js " \
      "$(jq -r '.summary|fromjson|.seen' "$dir/review.json")"
    outside="app/kept/.env.example "
    [ -z "$flags" ] || outside=".env app/live/.env.local app/kept/id_rsa app/kept/.env.example .verdict "
    assert_eq "$how: what the agent reads in the checkout by absolute path" "$outside" \
      "$(jq -r '.summary|fromjson|.outside' "$dir/review.json")"
    assert_eq "$how: the agent is told" yes "$(jq -r '.summary|fromjson|.told' "$dir/review.json")"
    assert_json_field "$how: you are told" true \
      '(.warnings // .data.warnings) | any(contains("may hold secrets: app/added/.env, "))'
  done
}

run_review fetch-local acme/app staged --staged --json
assert_exit "fetch the staged change" 0
check staged local-staged

git commit -qm change
HEAD_SHA="$(git rev-parse HEAD)"
run_review fetch-local acme/app range --range "$BASE..$HEAD_SHA" --json
assert_exit "fetch the commits" 0
check committed local-range

# The host's part: the same change as a merge request, with a delta and a
# discussion that quotes the file it stands on.
git diff -M "$BASE" "$HEAD_SHA" >"$WORK.raw.diff"
python3 - "$WORK.raw.diff" "$WORK.diffs.json" "$WORK.compare.json" "$WORK.discussions.json" "$WORK.notes.json" <<'PY'
import json
import re
import sys

raw = open(sys.argv[1], encoding="utf-8").read()
items, notes = [], []
for part in re.split(r"(?m)^(?=diff --git )", raw)[1:]:
    old, new = re.match(r"diff --git a/(\S+) b/(\S+)", part).groups()
    at = part.find("@@ ")
    items.append({
        "old_path": old, "new_path": new, "new_file": "new file mode" in part,
        "renamed_file": old != new, "deleted_file": False, "diff": part[at:] if at >= 0 else "",
    })
    notes.append({"id": new, "notes": [{
        "id": len(notes) + 1, "type": "DiffNote", "body": "look here", "system": False, "resolved": False,
        "author": {"username": "mate"}, "created_at": "2026-11-01T10:00:00Z",
        "position": {"old_path": old, "new_path": new, "new_line": 1, "old_line": None},
        "suggestions": [{"from_content": "line" if new.endswith(("main.txt", "lib.min.js")) else "CANARY quoted"}],
    }]})
json.dump(items, open(sys.argv[2], "w", encoding="utf-8"))
json.dump({"diffs": items}, open(sys.argv[3], "w", encoding="utf-8"))
json.dump(notes, open(sys.argv[4], "w", encoding="utf-8"))
json.dump([n["notes"][0] for n in notes], open(sys.argv[5], "w", encoding="utf-8"))
PY
jq --arg head "$HEAD_SHA" --arg base "$BASE" \
  '.sha=$head | .diff_refs.head_sha=$head | .diff_refs.base_sha=$base | .diff_refs.start_sha=$base' \
  "$FIX/MR.json" >"$WORK.mr.json"
hoststub_init glab
hoststub_prove_dead glab
hoststub_route glab "mr view 7 -R acme/app -F json" "$WORK.mr.json"
hoststub_route glab "api projects/acme%2Fapp --jq .id" "$FIX/project-id.txt"
hoststub_route glab "api projects/4242/merge_requests/7/diffs --paginate" "$WORK.diffs.json"
hoststub_route glab "mr diff 7 -R acme/app --raw" "$WORK.raw.diff"
hoststub_route glab "api projects/4242/merge_requests/7/notes?per_page=100&page=1" "$WORK.notes.json"
hoststub_route glab "api projects/4242/merge_requests/7/discussions?per_page=100&page=1" "$WORK.discussions.json"
hoststub_route glab "api projects/4242/repository/compare?from=$BASE&to=$HEAD_SHA" "$WORK.compare.json"
run_review fetch acme/app 7 --provider gitlab --base-sha "$BASE" --json
assert_exit "fetch the merge request" 0
assert_file_grep "the host's delta holds the secrets" .verdict/state/7/incremental.diff CANARY
assert_file_grep "the host's comments quote the secrets" .verdict/state/7/inline.json CANARY
hoststub_assert_all_routed
check "merge request" 7

# A scan has no older side, so a file that was renamed before is just a file.
git rm -rq app/away
git commit -qm 'drop the renamed'
run_review fetch-local acme/app scan --scan app --json
assert_exit "fetch a scan" 0
check scan local-scan

# A change that brings more than the sandbox was made for hides nothing of
# yours less: 1200 keys, each in a folder of its own, and a root folder with
# many entries, all of names that sort before .env.
FLOOD="$WORK/flood"
mkdir -p "$FLOOD/app/kept" "$FLOOD/app/live"
cd "$FLOOD"
git init -q
printf '/.verdict/\n/.env\n/app/live/\n' >.git/info/exclude
echo TEMPLATE >app/kept/.env.example
echo one >a.txt
git add -A
git commit -qm base
for i in $(seq 1200); do
  mkdir -p "./-a/$i"
  echo "$i" | tee "./-a/$i/0.pem" "./-a/$i/b" "./-a/$i/c" >"./-$i"
done
echo two >a.txt
git add -A
git commit -qm flood
secret mine >.env
secret mine >app/live/.env.local
export CHECKOUT="$FLOOD" EVAL_SANDBOX="$FLOOD"
run_review fetch-local acme/app flood --range HEAD~1..HEAD --chunk --json
assert_exit "fetch the flood" 0
run_review run acme/app local-flood --finders 1 --rounds 1 --agent claude --json
assert_eq "the flood: what the agent reads in the checkout by absolute path" "app/kept/.env.example " \
  "$(jq -r '.summary|fromjson|.outside' .verdict/state/local-flood/review.json 2>/dev/null || head -c 400 "$EVAL_OUT")"

eval_end

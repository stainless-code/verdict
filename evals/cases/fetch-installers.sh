#!/usr/bin/env bash
# The deploy of the docs takes both installers from the newest release. They are
# the ones of this checkout here, so a change to them that the deploy would no
# longer recognise fails before it is released.
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
# shellcheck source=../lib/common.sh
. "$HERE/../lib/common.sh"

BIN="$EVAL_SANDBOX/fetch-bin"
RELEASE="$EVAL_SANDBOX/release"
SITE="$EVAL_SANDBOX/site"
OUTPUT="$EVAL_SANDBOX/output"
REPO="https://github.com/stainless-code/verdict"
mkdir -p "$BIN" "$RELEASE"

# A curl that knows one release, in $RELEASE, and nothing else.
cat >"$BIN/curl" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
out="" url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    -w | --retry | --max-time) shift ;;
    https://*) url="$1" ;;
  esac
  shift
done
case "$url" in
  */releases/latest) printf '%s' "$FAKE_NEWEST" ;;
  */releases/download/v9.9.9/*)
    [ -f "$FAKE_RELEASE/${url##*/}" ] || exit 22
    cp "$FAKE_RELEASE/${url##*/}" "$out"
    ;;
  *) exit 22 ;;
esac
STUB
chmod +x "$BIN/curl"

fetch() { # newest
  rm -rf "$SITE"
  mkdir -p "$SITE"
  : >"$OUTPUT"
  EVAL_STATUS=0
  PATH="$BIN:$PATH" FAKE_NEWEST="$1" FAKE_RELEASE="$RELEASE" GITHUB_OUTPUT="$OUTPUT" \
    bash "$EVAL_ROOT/scripts/fetch-installers.sh" "$SITE" >"$EVAL_OUT" 2>"$EVAL_ERR" || EVAL_STATUS=$?
}
fill() { cp "$EVAL_ROOT/install.sh" "$EVAL_ROOT/install.ps1" "$RELEASE/"; }
refused() { # what, pattern
  if [ "$EVAL_STATUS" -ne 0 ] && grep -q "::error::.*$2" "$EVAL_ERR" && [ -z "$(ls "$SITE")" ] && ! grep -q "published=true" "$OUTPUT"; then
    good "$1 stops the deploy"
  else
    bad "$1: exit $EVAL_STATUS, $(cat "$EVAL_ERR")"
  fi
}

fill
fetch "$REPO/releases/tag/v9.9.9"
if [ "$EVAL_STATUS" -eq 0 ] && cmp -s "$SITE/install.sh" "$EVAL_ROOT/install.sh" &&
  cmp -s "$SITE/install.ps1" "$EVAL_ROOT/install.ps1" && grep -qx "published=true" "$OUTPUT" &&
  [ "$(grep -cE '^install_(sh|ps1)_sha=[0-9a-f]{64}$' "$OUTPUT")" -eq 2 ]; then
  good "the installers of this checkout are recognised and published"
else
  bad "the installers of this checkout: exit $EVAL_STATUS, $(cat "$EVAL_ERR")"
fi

echo "<html>Not Found</html>" >"$RELEASE/install.ps1"
fetch "$REPO/releases/tag/v9.9.9"
refused "an install.ps1 that is something else" "install.ps1 of v9.9.9"

fill
printf '#!/bin/sh\necho hello\n' >"$RELEASE/install.sh"
fetch "$REPO/releases/tag/v9.9.9"
refused "an install.sh that is something else" "install.sh of v9.9.9"

fill
rm "$RELEASE/install.ps1"
fetch "$REPO/releases/tag/v9.9.9"
refused "a release without install.ps1" "has no install.ps1"

fetch "$REPO/releases"
if [ "$EVAL_STATUS" -eq 0 ] && grep -qx "published=false" "$OUTPUT" && [ -z "$(ls "$SITE")" ]; then
  good "without any release, the site goes online without them"
else
  bad "without any release: exit $EVAL_STATUS, $(cat "$EVAL_ERR")"
fi

fetch "https://github.com/login"
refused "an answer that is no release" "no release and no list"

if grep -q "run: scripts/fetch-installers.sh apps/docs/dist" "$EVAL_ROOT/.github/workflows/deploy-docs.yml"; then
  good "the deploy uses this script"
else
  bad "deploy-docs.yml doesn't call scripts/fetch-installers.sh"
fi

eval_end

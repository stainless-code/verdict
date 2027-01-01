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

# A curl that knows one release, in $RELEASE, and the calls of the script word
# for word. Anything else is refused.
cat >"$BIN/curl" <<'STUB'
#!/usr/bin/env bash
set -euo pipefail
repo="https://github.com/stainless-code/verdict"
case "$*" in
  "-sSfL --retry 3 --max-time 60 -o /dev/null -w %{url_effective} $repo/releases/latest")
    printf '%s' "$FAKE_NEWEST"
    ;;
  "-sSfL --retry 3 --max-time 60 -o "*" $repo/releases/download/v9.9.9/install.sh" | \
    "-sSfL --retry 3 --max-time 60 -o "*" $repo/releases/download/v9.9.9/install.ps1")
    [ $# -eq 8 ] || exit 2
    [ -f "$FAKE_RELEASE/${8##*/}" ] || exit 22
    cp "$FAKE_RELEASE/${8##*/}" "$7"
    ;;
  *)
    echo "fetch-installers stub: unregistered curl $*" >&2
    exit 2
    ;;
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
sum() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }
fill() { cp "$EVAL_ROOT/install.sh" "$EVAL_ROOT/install.ps1" "$RELEASE/"; }
refused() { # what, pattern
  if [ "$EVAL_STATUS" -ne 0 ] && grep -q "::error::.*$2" "$EVAL_ERR" && [ -z "$(ls "$SITE")" ]; then
    good "$1 stops the deploy"
  else
    bad "$1: exit $EVAL_STATUS, $(cat "$EVAL_ERR")"
  fi
  assert_stream_nogrep "$1 isn't called published" "$OUTPUT" "published=true" "-F"
}

fill
fetch "$REPO/releases/tag/v9.9.9"
if [ "$EVAL_STATUS" -eq 0 ] && cmp -s "$SITE/install.sh" "$EVAL_ROOT/install.sh" &&
  cmp -s "$SITE/install.ps1" "$EVAL_ROOT/install.ps1" && grep -qx "published=true" "$OUTPUT" &&
  grep -qx "install_sh_sha=$(sum "$EVAL_ROOT/install.sh")" "$OUTPUT" &&
  grep -qx "install_ps1_sha=$(sum "$EVAL_ROOT/install.ps1")" "$OUTPUT"; then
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

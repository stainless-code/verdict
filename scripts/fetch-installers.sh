#!/usr/bin/env bash
# fetch-installers.sh <dir>: puts install.sh and install.ps1 of the newest
# release into <dir>, for the deploy of the docs. Without any release there is
# nothing to put there. With one, both have to be there and be ours, or this
# fails: a site without them answers 404 to everybody who installs from it.
set -euo pipefail

dest="${1:?usage: fetch-installers.sh <dir>}"
repo="https://github.com/stainless-code/verdict"
output="${GITHUB_OUTPUT:-/dev/null}"

fail() {
  echo "::error::$1" >&2
  exit 1
}

# GitHub answers with the page of the newest release, or with the list of all
# releases when there is none.
newest="$(curl -sSfL --retry 3 --max-time 60 -o /dev/null -w '%{url_effective}' "$repo/releases/latest")" ||
  fail "couldn't ask for the newest release"
case "$newest" in
  "$repo/releases/tag/"*) ;;
  "$repo/releases")
    echo "::notice::No release yet, so no install scripts."
    echo "published=false" >>"$output"
    exit 0
    ;;
  *) fail "no release and no list of releases: $newest" ;;
esac

tag="${newest##*/}"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
for name in install.sh install.ps1; do
  curl -sSfL --retry 3 --max-time 60 -o "$work/$name" "$repo/releases/download/$tag/$name" ||
    fail "$tag has no $name, or it didn't arrive"
done

# Where a comment stands can change. Without the address of the releases,
# neither of them could install anything.
IFS= read -r first <"$work/install.sh" || true
[ "$first" = '#!/bin/sh' ] || fail "install.sh of $tag doesn't begin like a shell script"
grep -q "^REPO_BASE='$repo/releases/download'" "$work/install.sh" ||
  fail "install.sh of $tag isn't the installer of Verdict"
grep -q "^\$RepoBase = '$repo/releases/download'" "$work/install.ps1" ||
  fail "install.ps1 of $tag isn't the installer of Verdict"

cp "$work/install.sh" "$work/install.ps1" "$dest/"
sum() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }
{
  echo "published=true"
  echo "install_sh_sha=$(sum "$dest/install.sh")"
  echo "install_ps1_sha=$(sum "$dest/install.ps1")"
} >>"$output"
echo "install scripts of $tag -> $dest"

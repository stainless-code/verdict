#!/usr/bin/env bash
# install-goreleaser.sh <dir>: GoReleaser as its own release ships it, for the
# Linux runner of the dry run. Both lines change together: the hash is the one
# in checksums.txt of that release.
set -euo pipefail

version=v2.19.0
sha256=ebc3194ad1d1b1787614405285a0039665cd4c5bd3305215a1b201600f90630b
file=goreleaser_Linux_x86_64.tar.gz

dir="${1:?usage: install-goreleaser.sh <dir>}"
if [ "$(uname -sm)" != "Linux x86_64" ]; then
  echo "install-goreleaser: made for Linux x86_64, this is $(uname -sm)" >&2
  exit 1
fi
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
curl -fsSL --retry 3 --max-time 120 -o "$work/$file" \
  "https://github.com/goreleaser/goreleaser/releases/download/$version/$file"
echo "$sha256  $work/$file" | sha256sum -c -
mkdir -p "$dir"
tar -xzf "$work/$file" -C "$dir" goreleaser
"$dir/goreleaser" --version | grep GitVersion

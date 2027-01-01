#!/bin/sh
set -eu

# The links of the docs site, as CI checks them. The site also lists the
# releases from GitHub: that this machine cannot ask for them now is no fault of
# the docs, and no reason to hold a push.
ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT/apps/docs"

if said=$(bun run validate --strict 2>&1); then
  echo "docs-links: ok"
  exit 0
fi
printf '%s\n' "$said" >&2
found=$(printf '%s\n' "$said" | sed -n 's/^\(BLUME_[A-Z_]*\) .*/\1/p' | sort -u)
if [ "$found" = BLUME_SOURCE_OFFLINE ]; then
  echo "docs-links: ok, without the releases that the site reads from GitHub"
  exit 0
fi
case $found in
  *BLUME_SOURCE_UNAVAILABLE*)
    # Only the page of the releases is missing then. Any other link is broken.
    if printf '%s\n' "$said" | grep '^BLUME_BROKEN' | grep -qv ' to /changelog[:/#]'; then
      exit 1
    fi
    echo "docs-links: ok, except for the links to the releases, which could not be read from GitHub even once (CI checks them)"
    exit 0 ;;
esac
exit 1

#!/bin/sh
set -eu

full=false
seen=false
while IFS= read -r path; do
  [ -n "$path" ] || continue
  seen=true
  case "$path" in
    apps/docs/* | apps/examples/* | .changeset/* | CHANGELOG.md | .github/ISSUE_TEMPLATE/*) ;;
    *) full=true ;;
  esac
done

[ "$seen" = true ] || full=true
printf 'full=%s\n' "$full"

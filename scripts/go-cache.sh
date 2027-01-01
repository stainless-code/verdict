#!/usr/bin/env bash
# What CI keeps between runs for one Go job: compiled packages, modules, and
# what golangci-lint knows of them.
#
#   paths  prints the three directories as step outputs
#   age    dates every restored file two days back
#   trim   deletes what the job did not use, and says whether the rest is small
#          enough to be stored
#
# Go and golangci-lint renew the date of a file that they use if it is older
# than an hour, and delete one that is older than five days. So a file that is
# still two days old when the job ends was not needed, and the cache never holds
# more than one run used, however often it is stored.
set -euo pipefail

limit_mib=3000
modules_limit_mib=500

lint_dir() {
  case "$(uname -s)" in
  Darwin) echo "$HOME/Library/Caches/golangci-lint" ;;
  Linux) echo "${XDG_CACHE_HOME:-$HOME/.cache}/golangci-lint" ;;
  *) echo "$LOCALAPPDATA/golangci-lint" ;;
  esac
}

# The module cache is kept as a whole or not at all: nothing says which of its
# files a job used. It holds the tools that CI runs, in every version so far.
dirs=()
for dir in "$(go env GOCACHE)" "$(lint_dir)"; do
  if [ -d "$dir" ]; then dirs+=("$dir"); fi
done

size() { du -cm "${dirs[@]}" | tail -1 | cut -f1; }

case "${1:-}" in
paths)
  echo "build=$(go env GOCACHE)"
  echo "modules=$(go env GOMODCACHE)"
  echo "lint=$(lint_dir)"
  ;;
age)
  if [ "${#dirs[@]}" -eq 0 ]; then exit 0; fi
  then="$(date -d '2 days ago' +%Y%m%d%H%M 2>/dev/null || date -v-2d +%Y%m%d%H%M)"
  find "${dirs[@]}" -type f -exec touch -t "$then" {} +
  ;;
trim)
  if [ "${#dirs[@]}" -eq 0 ]; then exit 0; fi
  before="$(size)"
  find "${dirs[@]}" -type f -mtime +0 -delete
  after="$(size)"
  echo "go cache: $before MiB, $after MiB of it used by this job"
  modules="$(du -sm "$(go env GOMODCACHE)" 2>/dev/null | cut -f1 || true)"
  if [ "${modules:-0}" -gt "$modules_limit_mib" ]; then
    echo "module cache: $modules MiB, over $modules_limit_mib MiB, so the next run starts it afresh"
    go clean -modcache
  fi
  if [ "$after" -gt "$limit_mib" ]; then
    echo "::warning::the Go cache of this job is $after MiB, over its limit of $limit_mib MiB, and is not stored"
    echo "store=false" >>"${GITHUB_OUTPUT:-/dev/null}"
  else
    echo "store=true" >>"${GITHUB_OUTPUT:-/dev/null}"
  fi
  ;;
*)
  echo "usage: go-cache.sh paths | age | trim" >&2
  exit 2
  ;;
esac

#!/bin/sh
set -eu

if ! command -v go >/dev/null 2>&1; then
  echo "pre-push: go not found — the Go gates are required (SKIP_PRE_PUSH=1 overrides)" >&2
  exit 1
fi

failed=0
fail() { printf 'pre-push: %s\n' "$1" >&2; failed=1; }

go build ./... || fail "go build ./... failed"
go vet ./... || fail "go vet ./... failed"
go test ./... || fail "go test ./... failed"

if command -v make >/dev/null 2>&1 && grep -q '^deadcode:' Makefile; then
  make deadcode || fail "make deadcode failed"
fi

if command -v make >/dev/null 2>&1 && grep -q '^cross:' Makefile; then
  make cross || fail "make cross failed"
fi

if command -v make >/dev/null 2>&1 && grep -q '^size:' Makefile; then
  make size || fail "make size failed"
fi

# The packages of both come from bun's cache once they were fetched.
if ! command -v node >/dev/null 2>&1; then
  echo "pre-push: node not found: the TypeScript client and the docs links are not checked (CI does)"
else
  make ts-types-check || fail "make ts-types-check failed"
  if ! command -v bun >/dev/null 2>&1; then
    echo "pre-push: bun not found: the TypeScript client and the docs links are not checked (CI does)"
  else
    { bun install --cwd clients/ts --frozen-lockfile && make clients-ts; } || fail "make clients-ts failed"
    { bun install --cwd apps/docs --frozen-lockfile && sh scripts/docs-links.sh; } ||
      fail "the docs have a broken link (bun run validate --strict in apps/docs)"
  fi
fi

pinned="$(awk '/golangci-lint-action/ { found = 1 } found && /^[[:space:]]*version:/ {
  sub(/#.*/, ""); sub(/^[[:space:]]*version:[[:space:]]*/, ""); sub(/[[:space:]]*$/, ""); print; exit
}' .github/workflows/ci.yml)"
lint="$(command -v golangci-lint || true)"
if [ -z "$lint" ] && [ -x "$(go env GOPATH)/bin/golangci-lint" ]; then
  lint="$(go env GOPATH)/bin/golangci-lint"
fi
if [ -z "$pinned" ]; then
  echo "pre-push: no golangci-lint version pinned in .github/workflows/ci.yml — lint skipped"
elif [ -z "$lint" ]; then
  echo "pre-push: golangci-lint $pinned not installed — lint skipped"
  echo "pre-push: install the pinned release binary (a go install build reports phantom revive findings):"
  echo "  curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$pinned/install.sh | sh -s -- -b \"\$(go env GOPATH)/bin\" \"$pinned\""
else
  have="$("$lint" version --short 2>/dev/null | head -1 || true)"
  if [ -z "$have" ]; then
    have="$("$lint" --version 2>/dev/null | awk '{ print $NF }' || true)"
  fi
  case "$have" in v*) ;; *) have="v$have" ;; esac
  if [ "$have" = "$pinned" ]; then
    "$lint" run --timeout=10m || fail "golangci-lint found issues"
  else
    echo "pre-push: golangci-lint $pinned pinned, found $have — lint skipped (versions disagree)"
    echo "pre-push: install the pinned release binary (a go install build reports phantom revive findings):"
    echo "  curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$pinned/install.sh | sh -s -- -b \"\$(go env GOPATH)/bin\" \"$pinned\""
  fi
fi

exit "$failed"

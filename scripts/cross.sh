#!/bin/sh
set -eu

ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$ROOT"

pairs=$(go run ./cmd/crossplatforms)
for pair in $pairs; do
  GOOS=${pair%%/*}
  GOARCH=${pair##*/}
  echo "cross: $GOOS/$GOARCH"
  # CGO_ENABLED=0 and -trimpath match the release build in .goreleaser.yml, so
  # that `make size` finds every package compiled. Without it, vet compiles all
  # of them once more.
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath ./...
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go vet -trimpath ./...
done
printf 'cross: %s platforms built and vetted\n' "$(printf '%s\n' "$pairs" | wc -l | tr -d ' ')"

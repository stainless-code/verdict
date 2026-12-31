GO := go
BIN := bin/verdict
TSC := clients/ts/node_modules/.bin/tsc
GOVULNCHECK_VERSION ?= v1.9.0
DEADCODE_VERSION ?= v0.52.0
GORELEASER ?= goreleaser
GORELEASER_VERSION ?= v2.19.0

.PHONY: build
build:
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -trimpath -o $(BIN) ./cmd/verdict
	@# The skill shim finds a binary at <skill>/bin/verdict; point a checkout's
	@# skill dir at the build output (untracked, gitignored, never shipped).
	ln -sfn ../../bin skills/verdict/bin

.PHONY: hooks
hooks:
	git config core.hooksPath hooks
	@echo "hooks: pre-commit + pre-push wired ($(CURDIR)/hooks, relative to the checkout)"

.PHONY: gofmt-check
gofmt-check:
	test -z "$$(gofmt -l .)"

.PHONY: vet
vet:
	$(GO) vet ./...
	$(GO) mod verify

.PHONY: cross
cross:
	sh scripts/cross.sh

.PHONY: size
size:
	sh scripts/size.sh

.PHONY: test-race
# Go starts packages in this order, and each one once. The longest come first, so
# that none of them runs alone at the end.
test-race:
	$(GO) test -race -shuffle=on -count=1 $(shell cat scripts/long-packages.txt) ./...

FUZZTIME ?= 30s
FUZZ_TARGETS := \
	./internal/core/backtest:FuzzParseFixHunks \
	./internal/core/quality:FuzzMatchFixtureRule \
	./internal/core/index:FuzzScanPython \
	./internal/core/index:FuzzScanTypeScript \
	./internal/core/record:FuzzCheckReview \
	./internal/core/record:FuzzNormalizeReview \
	./internal/core/threads:FuzzProviderMappers \
	./internal/core/verify:FuzzGate \
	./internal/core/verify:FuzzGitIndex \
	./internal/dashboard:FuzzDecode \
	./internal/dashboard:FuzzDecoder \
	./internal/dashboard:FuzzTruncate \
	./internal/evidence:FuzzMatchQuote \
	./internal/hunks:FuzzFiles \
	./internal/hunks:FuzzSectionNames \
	./internal/hunks:FuzzParse \
	./internal/jq:FuzzDecodeJSONLOrdered \
	./internal/jq:FuzzDecodeOrdered \
	./internal/mcp:FuzzServeFrames \
	./internal/mcpconfig:FuzzMergeJSON \
	./internal/mcpconfig:FuzzMergeTOML \
	./internal/release:FuzzExtractTarGz \
	./internal/release:FuzzExtractZip \
	./internal/sqliteread:FuzzTable \
	./internal/untrusted:FuzzFlatten \
	./internal/untrusted:FuzzMarkdown \
	./internal/untrusted:FuzzSanitizedJoin \
	./internal/untrusted:FuzzSplit

.PHONY: fuzz
fuzz:
	@set -eu; for target in $(FUZZ_TARGETS); do \
		pkg=$${target%%:*}; fn=$${target##*:}; \
		echo "fuzz: $$fn in $$pkg for $(FUZZTIME)"; \
		$(GO) test -run='^$$' -fuzz="^$$fn$$" -fuzztime=$(FUZZTIME) "$$pkg"; \
	done

# bench runs every benchmark in the tree; the nightly ci.yml lane calls it and
# uploads the output as an artifact. Five short runs per benchmark is the sample
# benchstat needs to tell a regression from runner noise, and a run nobody stores
# cannot be compared against the last night's.
BENCHTIME ?= 200ms
BENCHCOUNT ?= 5

.PHONY: bench
bench:
	$(GO) test -run='^$$' -bench=. -benchmem -benchtime=$(BENCHTIME) -count=$(BENCHCOUNT) ./...

.PHONY: vuln
vuln:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: deadcode
deadcode:
	sh scripts/deadcode.sh $(DEADCODE_VERSION)

.PHONY: verify-stamp
verify-stamp:
	sh scripts/verify-stamp.sh clean
	head=$$(git rev-parse HEAD) && sh scripts/prepush-checks.sh && sh scripts/verify-stamp.sh write "$$head"

.PHONY: ci-go
ci-go: gofmt-check schemas-check ts-types-check vet deadcode test-race vuln

.PHONY: evals
evals: build
	test -x "$(CURDIR)/$(BIN)" || { echo "evals: $(BIN) missing after build (not silently testing nothing)" >&2; exit 1; }
	EVAL_CLI="$(CURDIR)/$(BIN)" ./evals/run.sh

.PHONY: evals-go
evals-go: evals

.PHONY: clean
clean:
	rm -f $(BIN)

.PHONY: schemas
schemas:
	$(GO) run ./cmd/schemagen -write

.PHONY: schemas-check
schemas-check:
	$(GO) run ./cmd/schemagen

# schemas-baseline re-takes the snapshot of the published schemas. The
# additive-evolution test compares the generator against this snapshot, and
# schemas-check compares it whole, so update it in the same commit whenever the
# generator's shape moves — an addition included, since a stale snapshot cannot
# report the new field's removal.
.PHONY: schemas-baseline
schemas-baseline:
	$(GO) run ./cmd/schemagen -write -dir internal/schemagen/testdata/baseline

# formula-audit renders dist/verdict.rb and grades it with brew style and
# brew audit --strict inside a throwaway, trusted local tap (Homebrew 7 refuses
# both on a bare file). Needs Homebrew; skips with a notice where it is absent.
.PHONY: formula-audit
formula-audit:
	node scripts/generate-formula.mjs --dist dist --out dist/verdict.rb
	sh scripts/brew-audit.sh dist/verdict.rb

.PHONY: release-dry-run
release-dry-run:
	$(GORELEASER) check
	node scripts/release-notes.mjs "$$(node -p "require('./package.json').version")" > /dev/null
	rm -rf dist
	@set -e; dir="$$(mktemp -d)"; trap 'rm -rf "$$dir"' EXIT; \
	  vsix="verdict-$$(node -p "require('./package.json').version").vsix"; \
	  printf 'placeholder\n' > "$$dir/$$vsix"; \
	  VERDICT_VSIX="$$dir/$$vsix" $(GORELEASER) release --snapshot --clean --skip=sign,sbom; \
	  grep -q "  $$vsix\$$" dist/checksums.txt || { echo "release-dry-run: checksums.txt does not list $$vsix" >&2; exit 1; }
	mkdir -p dist/fakebin
	cp scripts/fake-npm.sh dist/fakebin/npm
	chmod +x dist/fakebin/npm
	VERDICT_CLIENT_DIR="$(CURDIR)/dist/client" bash scripts/release.sh client
	PATH="$(CURDIR)/dist/fakebin:$(PATH)" node scripts/publish-npm.mjs --dry-run --require-client --client-dist="$(CURDIR)/dist/client"
	node scripts/generate-formula.mjs --dist dist --out dist/verdict.rb
	sh scripts/brew-audit.sh dist/verdict.rb
	for d in dist/npm/*/; do (cd "$$d" && npm pack --dry-run > /dev/null); done
	$(GO) test -count=1 ./release/

# The runnable examples (examples/typescript-client) run here too: they import
# clients/ts/dist, so the tsc build above must land first, and
# clients/ts/test/examples.test.mjs executes all three against this binary.
.PHONY: clients-ts
clients-ts: build
	@[ -x $(TSC) ] || { echo "clients-ts: $(TSC) missing: run bun install --cwd clients/ts first" >&2; exit 1; }
	go run ./cmd/tsgen
	node clients/ts/scripts/gen-ts-types.mjs --check
	$(TSC) -p clients/ts/tsconfig.json
	node --test internal/webui/test/*.test.mjs
	VERDICT_BIN="$(CURDIR)/$(BIN)" node --test clients/ts/test/*.test.mjs
	$(TSC) --noEmit -p clients/ts/tsconfig.types.json
	$(TSC) --noEmit -p examples/typescript-client

# clients-python runs the dependency-free Python example against the built
# binary: one success, one typed refusal, one exit-2 usage error, and the demo
# script. smoke.sh skips (exit 0) when python3 is absent, installs nothing,
# and touches no network, so the target stays safe on a bare machine.
.PHONY: clients-python
clients-python: build
	VERDICT_BIN="$(CURDIR)/$(BIN)" ./examples/python-client/smoke.sh

.PHONY: tsgen
tsgen:
	go run ./cmd/tsgen -write

# ts-types-check fails when the generated TypeScript envelope types drift from
# the published schemas. It is separate from tsgen: tsgen writes the refusal
# codes from the Go table, while the envelope types come from the schema files
# through a node script, so a schema change can leave types.gen.ts stale while
# `make schemas-check` and every Go test stay green (it happened twice in one
# wave). Wired into ci-go so drift fails CI instead of surprising a reviewer.
.PHONY: ts-types-check
ts-types-check:
	node clients/ts/scripts/gen-ts-types.mjs --check

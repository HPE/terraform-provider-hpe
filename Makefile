#(C) Copyright 2025-2026 Hewlett Packard Enterprise Development LP
#
# Note: this Makefile works with GNUMake and BSDMake
#

.PHONY: build hooks linter lint lint-ci value-state-check test test-json docs sweep build-render-tool

# Usage: make sweep SWEEP=resource_name SWEEP_SYSTEMS=systemname SWEEP_PREFIX=prefix
# SWEEP_PREFIX optionally overrides the resource-name prefix the sweeper matches
# (default: TestAccMorpheus). Leave unset for normal test cleanup.
SWEEP ?= all
SWEEP_SYSTEMS ?= all
SWEEP_PREFIX ?=
SWEEP_RUN_ARGS = $(if $(filter all,$(SWEEP)),,-sweep-run=$(SWEEP))

# Per-package timeout for the acceptance test targets (`test`, `test-json`).
# Acceptance tests provision real infrastructure; on slower backends a single
# instance can take ~25m to provision, and packages such as the instance
# resource run several such tests in parallel (with multi-step update tests
# provisioning twice), so the default needs generous headroom. Override per run,
# e.g. `make test TEST_TIMEOUT=180m`.
TEST_TIMEOUT ?= 120m

build:
	go build

# Install the tracked git hooks (.githooks/pre-push): lint, docs and unit-test
# gates run before every push because the Lint/Test/Docs CI workflows are
# disabled (see .github/workflows/{lint,test,docs}.yaml). init.sh in the
# tooling workspace runs this automatically; for a standalone clone, run once:
#     make hooks
hooks:
	git config core.hooksPath .githooks
	@echo "pre-push hook enabled (core.hooksPath=.githooks)"

linter:
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0

# The vendored Morpheus SDK (internal/sdk/{oapigen,legacy}) is generated /
# hand-written third-party code that is not subject to the provider's lint
# rules, so it is excluded from the lint *target* set: the linters only run on
# the packages listed here. (The `paths:` exclusion in .golangci.yml filters
# reported issues only; it does not reduce the analysis.) The SDK is still
# compiled for export data and read as a dependency by the few fact-carrying
# analyzers -- a few seconds on a cold cache, nothing when warm -- which is far
# cheaper than linting ~4k generated files as targets.
LINT_DIRS = $$(packages="$$(go list -f '{{.ImportPath}} {{.Dir}}' ./...)" && printf '%s\n' "$$packages" | awk 'NF && $$1 !~ /\/internal\/sdk(\/|$$)/ { print $$2 }' | tr '\n' ' ')

# Fail the build when a generated framework *Value type is constructed without
# setting `state` (MORPH-16289): such a value lowers to a null tftypes value and
# silently discards its attributes. Cheap stdlib AST check; part of every lint.
value-state-check:
	go run ./cmd/valuestatecheck ./morpheus/framework

lint: value-state-check
	set -e; \
	dirs="$(LINT_DIRS)"; \
	test -n "$$dirs" || { echo "no lint targets found (go list produced nothing)" >&2; exit 1; }; \
	golangci-lint run $$dirs

# The reduced set the Lint workflow runs (see .github/workflows/lint.yaml).
#
# NOTE: that workflow is currently DISABLED in CI (manual trigger only) --
# golangci-lint is OOM-killed on a standard runner even with this reduced set,
# and no larger runner is available. `make lint` above is therefore the real
# gate: it keeps FULL coverage and is run locally before every commit.
#
# The SSA/fact-based linters (unused, staticcheck, govet) dominate
# golangci-lint's peak memory and pushed the ~7 GB runner into an OOM kill
# (exit 143) on the full package set; gosec was dropped for timeouts. This
# target keeps the cheap AST linters and drops those four, which cuts peak
# memory and runs ~3x faster. Keep the --disable list in sync with the lint
# workflow.
lint-ci: value-state-check
	set -e; \
	dirs="$(LINT_DIRS)"; \
	test -n "$$dirs" || { echo "no lint targets found (go list produced nothing)" >&2; exit 1; }; \
	golangci-lint run --disable=gosec,unused,staticcheck,govet $$dirs

test:
	pkgs=$$(go list ./... | grep -v '/internal/sdk'); \
	env TF_ACC=1 \
	go test -v -cover -count 1 -timeout $(TEST_TIMEOUT) $$pkgs

# Same as `test` but emits machine-readable `go test -json` on stdout (and
# nothing else, so the stream stays valid JSON). Used by the nightly runner to
# capture a full, parseable log including API traces. The leading `@` keeps the
# recipe command out of stdout.
test-json:
	@pkgs=$$(go list ./... | grep -v '/internal/sdk'); \
	env TF_ACC=1 \
	go test -json -cover -count 1 -timeout $(TEST_TIMEOUT) $$pkgs

unit-tests:
	# The unit tests of every package but the generated SDK trees (oapigen,
	# sdkfull): plugin-framework and SDKv2 resources and data sources, the
	# provider package and the hand-written legacy SDK. Acceptance tests are
	# skipped by name (anchored: an unanchored `TestAcc` would also drop
	# TestActive*/TestAccount*...), which also skips the few plan-time tests
	# that carry the TestAcc prefix with IsUnitTest; sweep tests sit behind
	# the `sweep` build tag and are not listed.
	pkgs=$$(go list ./... | grep -Ev '/internal/sdk/(oapigen|sdkfull)(/|$$)'); \
	go test -v -count=1 -short -skip '^TestAcc' $$pkgs
	TF_ACC= go test -race -count=1 -short -run '^TestUnit' ./morpheus/framework/resources/appliancesetup

collect-test-results:
	./scripts/collect-test-results.bash

build-render-tool:
	go build -o bin/render ./cmd/render

docs: build-render-tool
	go generate ./...
	cd tools && go generate

# -sweep-allow-failures keeps the run going when an individual sweeper fails.
# Without it the first failure aborts the whole sweep in map-iteration order,
# so unrelated resources are left on the appliance and the leak compounds.
sweep:
	env TF_ACC_SWEEP_PREFIX=$(SWEEP_PREFIX) \
	go test -v -tags sweep ./morpheus/testhelpers/sweep/... -sweep=$(SWEEP_SYSTEMS) -sweep-allow-failures $(SWEEP_RUN_ARGS)

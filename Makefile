# The modules, each with its own go.mod, tags and releases. They require
# nothing of each other, so each is built and checked on its own (GOWORK=off).
# Override to check a subset: make test MODULES=gitx.
MODULES ?= gitx doccheck modarchive
# Staticcheck runs on Go 1.27.4 or later whatever toolchain vets. Earlier 1.27
# releases write export data with a type's generic methods moved last, so its
# facts for every method declared after a generic one belong to another method
# (golang/go#82106), and SA4023 can panic on them.
STATICCHECK := GOTOOLCHAIN=go1.27.4 go run honnef.co/go/tools/cmd/staticcheck@v0.8.2
# go fix's fixers and gofmt come with the toolchain, so the checks pin the
# same release.
GOFIX := GOTOOLCHAIN=go1.27.4 go fix
GOFMT = $(shell GOTOOLCHAIN=go1.27.4 go env GOROOT)/bin/gofmt
# The lint toolchain release .lint-toolchain.lock.json pins, with its
# baseline configuration. Every issue is reported: there is no overlay
# narrowing it to new ones.
LINT_TOOLCHAIN ?= $(CURDIR)/tools/lint-toolchain
GOLANGCI_LINT := GOTOOLCHAIN=go1.27.4 $(LINT_TOOLCHAIN) run
# actionlint checks every workflow: its YAML, its expressions and the contexts
# they read. Its shellcheck and pyflakes integrations are off: neither is
# pinned here, so a runner's copy would decide the result.
ACTIONLINT := go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12 -shellcheck= -pyflakes=
GOVULNCHECK := GOTOOLCHAIN=go1.27.4 go run golang.org/x/vuln/cmd/govulncheck@v1.10.0
RACE ?= -race

# $(call each,<command>): run a command in every module's directory,
# outside any workspace, stopping at the first failure.
define each
set -e; for m in $(MODULES); do echo "== $$m"; (cd $$m && GOWORK=off $(1)); done
endef

.PHONY: ci test lint lint-workflows fix docs-check vulncheck

## ci: everything CI checks.
ci: lint test docs-check vulncheck

## test: every module's tests under the race detector.
test:
	$(call each,go test $(RACE) -count=1 ./...)

## lint: actionlint over the workflows, gofmt over every tracked Go file, then
## per module go mod tidy -diff, go vet, go fix -diff, staticcheck and
## golangci-lint. make fix applies gofmt's and go fix's changes.
lint: lint-workflows
	@unformatted="$$(git ls-files '*.go' | xargs $(GOFMT) -l)" || exit 1; \
	if [ -n "$$unformatted" ]; then printf 'gofmt: run make fix\n%s\n' "$$unformatted"; exit 1; fi
	$(call each,go mod tidy -diff)
	$(call each,go vet ./...)
	$(call each,$(GOFIX) -diff ./...)
	$(call each,$(STATICCHECK) ./...)
	$(call each,$(GOLANGCI_LINT) ./...)

lint-workflows:
	$(ACTIONLINT)

fix:
	git ls-files '*.go' | xargs $(GOFMT) -w
	$(call each,$(GOFIX) ./...)

## docs-check: every module's Markdown against its code, by doccheck built
## from this checkout.
docs-check:
	cd doccheck && GOWORK=off go run . -root .. -allow ../.doccheck.json

## vulncheck: govulncheck over every module against the vulnerability database
## as it stands: it fails on a vulnerability the code calls, not on one in a
## package it never reaches. CI runs it weekly whether main moved or not.
vulncheck:
	$(call each,$(GOVULNCHECK) ./...)

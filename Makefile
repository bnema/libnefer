.PHONY: test test-modules test-debug coverage-check coverage-update race vet cross lint mocks mocks-check fakes-check perf-check fmt-check check-modules imports-check examples-check docs-check check e2e print-modules print-excluded-modules

# mockery from PATH, else from the Go bin directory.
MOCKERY ?= $(or $(shell command -v mockery 2>/dev/null),$(shell go env GOPATH)/bin/mockery)
MODULES ?= . ai mux vt wayland gui
# Directories with a go.mod that are not checked, such as example modules.
EXCLUDED_MODULES := gui/examples
$(if $(strip $(MODULES)),,$(error MODULES is empty: nothing to check))
# The e2e-tagged files are in the root module.
ROOT := $(filter .,$(MODULES))
# gui has an import rule and an examples module of its own.
GUI := $(filter gui,$(MODULES))

test: test-modules test-debug

test-modules:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=0 go test ./...) || exit 1; done

# Tests behind the gui debug build tag.
test-debug:
	$(if $(GUI),cd gui && CGO_ENABLED=0 go test -tags gui_debug ./internal/ui)

# Runs the tests of test-modules without opt-ins such as RENDER_NODE, and fails
# when a package covers less than in its module's coverage.baseline.
coverage-check:
	@scripts/coverage-check.sh check $(MODULES)

coverage-update:
	@scripts/coverage-check.sh update $(MODULES)

race:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=1 go test -race ./...) || exit 1; done

vet:
	@for m in $(MODULES); do (cd $$m && go vet ./...) || exit 1; done
	$(if $(ROOT),go vet -tags e2e ./...)
	$(if $(GUI),cd gui && go vet -tags gui_debug ./...)
	$(if $(GUI),cd gui && GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet .)

# mux also supports macOS and arm64, which CI has no runner for.
cross:
	@for t in linux/arm64 darwin/arm64; do \
		(cd mux && CGO_ENABLED=0 GOOS=$${t%/*} GOARCH=$${t#*/} go vet ./...) || exit 1; \
	done

lint:
	@for m in $(MODULES); do (cd $$m && staticcheck ./...) || exit 1; done
	$(if $(ROOT),staticcheck -tags e2e ./...)

# mockery v3 errors out when no packages are configured; skip those modules.
mocks:
	@for m in $(MODULES); do \
		[ -f $$m/.mockery.yml ] || { echo "mocks: $$m: missing .mockery.yml" >&2; exit 1; }; \
		if awk '/^[^ \t#]/ { p = /^packages:/; if (p && !/^packages:[ \t]*(\{[ \t]*\}|null|~)?[ \t]*(#.*)?$$/) f = 1; next } \
			p && /^[ \t]+[^ \t#]/ { f = 1 } END { exit !f }' $$m/.mockery.yml; then (cd $$m && $(MOCKERY)) || exit 1; \
		else echo "mocks: $$m: no packages configured, skipping"; fi; \
	done

# Committed mocks must match the ports. The version is the one CI installs.
MOCKERY_VERSION := v3.9.2

mocks-check:
	@MOCKERY="$(MOCKERY)" MOCKERY_VERSION=$(MOCKERY_VERSION) scripts/mocks-check.sh $(MODULES)

fakes-check:
	@scripts/fakes-check.sh

# Allocation guards (testing.AllocsPerRun). The root module has some, so none
# running there is a failure.
perf-check:
	@for m in $(MODULES); do \
		out="$$(cd $$m && CGO_ENABLED=0 go test -run Alloc -count=1 ./...)"; rc=$$?; printf '%s\n' "$$out"; \
		[ $$rc -eq 0 ] || exit $$rc; \
		[ $$m != . ] || printf '%s\n' "$$out" | grep '^ok ' | grep -qv 'no tests to run' || { echo 'perf-check: no allocation test ran' >&2; exit 1; }; \
	done

fmt-check:
	@scripts/fmt-check.sh

check-modules:
	@scripts/check-modules.sh >/dev/null

imports-check:
	$(if $(GUI),gui/scripts/check-imports.sh)

# The examples module is not in MODULES: built, vetted and tested here, without
# a compositor.
examples-check:
	$(if $(GUI),cd gui/examples && CGO_ENABLED=0 go build ./... && CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 staticcheck ./... && CGO_ENABLED=0 go test ./...)

# Every page, whatever MODULES is.
docs-check:
	@scripts/docs-check.sh

# coverage-check runs the module tests, so check does not run them twice.
check: check-modules fmt-check vet lint coverage-check test-debug fakes-check mocks-check perf-check imports-check examples-check docs-check

# For scripts/check-modules.sh.
print-modules:
	@echo $(MODULES)
print-excluded-modules:
	@echo $(EXCLUDED_MODULES)

# Integration tests, run before each tag; not part of check. Needs neferwl (or
# NEFERWL_BIN), foot, nvim, glslc, a Vulkan device and its validation layer,
# /dev/udmabuf and a render node (RENDER_NODE when the machine has several). Fails on any unlisted skip.
e2e:
	@scripts/e2e.sh $(MODULES)

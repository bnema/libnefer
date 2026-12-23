.PHONY: test race vet cross lint mocks mocks-check fakes-check perf-check fmt-check check e2e print-modules

# mockery from PATH, else from the Go bin directory.
MOCKERY ?= $(or $(shell command -v mockery 2>/dev/null),$(shell go env GOPATH)/bin/mockery)
MODULES ?= . ai mux
# The e2e-tagged files are in the root module.
ROOT := $(filter .,$(MODULES))

test:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=0 go test ./...) || exit 1; done

race:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=1 go test -race ./...) || exit 1; done

vet:
	@for m in $(MODULES); do (cd $$m && go vet ./...) || exit 1; done
	$(if $(ROOT),go vet -tags e2e ./...)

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
		if grep -qE '^  [^ #]' $$m/.mockery.yml; then (cd $$m && $(MOCKERY)) || exit 1; \
		else echo "mocks: $$m: no packages configured, skipping"; fi; \
	done

# Committed mocks must match the ports, in every module. The version is the one CI installs.
MOCKERY_VERSION := v3.9.2
MOCK_PATHS := ':(glob)**/mocks/**' ':(glob)**/*_mock_test.go'

mocks-check:
	@v="$$($(MOCKERY) version)"; [ "$$v" = "$(MOCKERY_VERSION)" ] || { echo "mocks-check: need mockery $(MOCKERY_VERSION), $(MOCKERY) is '$$v'" >&2; exit 1; }
	@$(MAKE) --no-print-directory mocks
	git diff --exit-code -- $(MOCK_PATHS)
	@out="$$(git ls-files --others --exclude-standard -- $(MOCK_PATHS))" || exit 1; \
	[ -z "$$out" ] || { printf 'untracked mocks:\n%s\n' "$$out" >&2; exit 1; }

# Tests use Mockery mocks, never hand-written doubles.
# Exception: net.Pipe peers in control/unixsock tests (synctest) stand in for the wire, not a port; they are not named fake/stub/etc.
fakes-check:
	@rc=0; grep -rniE '^\s*type\s+\w*(fake|stub|spy|dummy|mock)\w*|^\s*\w*(fake|stub|spy|dummy|mock)\w*(\[[^]]*\])?\s+(struct|interface)\b' \
		--include='*_test.go' --exclude='*_mock_test.go' --exclude-dir=.worktrees . || rc=$$?; \
	[ $$rc -eq 1 ] || { [ $$rc -eq 0 ] && echo 'handwritten test double: generate with Mockery v3' >&2; exit 1; }

# Allocation guards (testing.AllocsPerRun).
perf-check:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=0 go test -run TestAlloc -count=1 ./...) || exit 1; done

# Tracked Go files only, so ignored worktrees are not scanned.
fmt-check:
	@out="$$(gofmt -l $$(git ls-files '*.go'))" || exit 1; \
	[ -z "$$out" ] || { printf 'unformatted Go files:\n%s\n' "$$out" >&2; exit 1; }

check: fmt-check vet lint test fakes-check mocks-check perf-check

# For scripts/affected-modules.sh.
print-modules:
	@echo $(MODULES)

# Integration tests, run before each tag; not part of check. Needs neferwl (or
# NEFERWL_BIN), foot, nvim and a Vulkan device. Fails on any unlisted skip.
e2e:
	@scripts/e2e.sh $(MODULES)

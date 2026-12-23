.PHONY: test race vet cross lint mocks mocks-check fakes-check check e2e

# mockery from PATH, else from the Go bin directory.
MOCKERY ?= $(or $(shell command -v mockery 2>/dev/null),$(shell go env GOPATH)/bin/mockery)
MODULES ?= . ai mux

test:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=0 go test ./...) || exit 1; done

race:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=1 go test -race ./...) || exit 1; done

vet:
	@for m in $(MODULES); do (cd $$m && go vet ./...) || exit 1; done
	go vet -tags e2e ./...

# mux also supports macOS and arm64, which CI has no runner for.
cross:
	@for t in linux/arm64 darwin/arm64; do \
		(cd mux && CGO_ENABLED=0 GOOS=$${t%/*} GOARCH=$${t#*/} go vet ./...) || exit 1; \
	done

lint:
	@for m in $(MODULES); do (cd $$m && staticcheck ./...) || exit 1; done
	staticcheck -tags e2e ./...

# mockery v3 errors out when no packages are configured; skip those modules.
mocks:
	@for m in $(MODULES); do \
		if grep -qE '^  [^ #]' $$m/.mockery.yml; then (cd $$m && $(MOCKERY)) || exit 1; \
		else echo "mocks: $$m: no packages configured, skipping"; fi; \
	done

# Committed mocks must match the ports.
mocks-check: mocks
	@for m in $(MODULES); do \
		git diff --exit-code -- $$m/internal/mocks || exit 1; \
		test -z "$$(git ls-files --others --exclude-standard -- $$m/internal/mocks)" || { echo "untracked mocks in $$m/internal/mocks" >&2; exit 1; }; \
	done

# Tests use Mockery mocks, never hand-written doubles.
# Exception: net.Pipe peers in control/unixsock tests (synctest) stand in for the wire, not a port; they are not named fake/stub/etc.
fakes-check:
	@out="$$(find . -path ./.worktrees -prune -o -name '*_test.go' -print0 | xargs -0 -r grep -nEi '^[[:space:]]*type[[:space:]]+(fake|stub|spy|dummy|mock)')"; \
	if [ -n "$$out" ]; then printf '%s\n' "$$out" 'handwritten test double: generate with Mockery v3' >&2; exit 1; fi

check: vet lint test fakes-check mocks-check

# Needs neferwl (or NEFERWL_BIN), foot, nvim and a Vulkan device; not part of check.
e2e:
	CGO_ENABLED=0 go test -tags e2e -count=1 -v ./internal/headless

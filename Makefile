.PHONY: test race vet lint mocks mocks-check fakes-check check

# mockery from PATH, else from the Go bin directory.
MOCKERY ?= $(or $(shell command -v mockery 2>/dev/null),$(shell go env GOPATH)/bin/mockery)
MODULES ?= . ai

test:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=0 go test ./...) || exit 1; done

race:
	@for m in $(MODULES); do (cd $$m && CGO_ENABLED=1 go test -race ./...) || exit 1; done

vet:
	@for m in $(MODULES); do (cd $$m && go vet ./...) || exit 1; done

lint:
	@for m in $(MODULES); do (cd $$m && staticcheck ./...) || exit 1; done

mocks:
	$(MOCKERY)

# Committed mocks must match the ports.
mocks-check: mocks
	git diff --exit-code -- internal/mocks
	@test -z "$$(git ls-files --others --exclude-standard -- internal/mocks)"

# Tests use Mockery mocks, never hand-written doubles.
# Exception: net.Pipe peers in control/unixsock tests (synctest) stand in for the wire, not a port; they are not named fake/stub/etc.
fakes-check:
	@out="$$(find . -path ./.worktrees -prune -o -name '*_test.go' -print0 | xargs -0 -r grep -nEi '^[[:space:]]*type[[:space:]]+(fake|stub|spy|dummy|mock)')"; \
	if [ -n "$$out" ]; then printf '%s\n' "$$out" 'handwritten test double: generate with Mockery v3' >&2; exit 1; fi

check: vet lint test fakes-check mocks-check

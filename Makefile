.PHONY: test race vet lint mocks mocks-check fakes-check check

MOCKERY ?= $(HOME)/go/bin/mockery

test:
	CGO_ENABLED=0 go test ./...

race:
	CGO_ENABLED=1 go test -race ./...

vet:
	go vet ./...

lint:
	staticcheck ./...

# mockery v3 errors out when no packages are configured; skip until some are.
mocks:
	@if grep -qE '^  [^ #]' .mockery.yml; then $(MOCKERY); else echo 'mocks: no packages configured, skipping'; fi

# Committed mocks must match the ports.
mocks-check: mocks
	git diff --exit-code -- internal/mocks
	@test -z "$$(git ls-files --others --exclude-standard -- internal/mocks)"

# Tests use Mockery mocks, never hand-written doubles.
fakes-check:
	@out="$$(find . -path ./.worktrees -prune -o -name '*_test.go' -print0 | xargs -0 -r grep -nEi '^[[:space:]]*type[[:space:]]+(fake|stub|spy|dummy|mock)')"; \
	if [ -n "$$out" ]; then printf '%s\n' "$$out" 'handwritten test double: generate with Mockery v3' >&2; exit 1; fi

check: vet lint test fakes-check mocks-check

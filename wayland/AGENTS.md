# Repository rules

- Go 1.27 only. Normal builds/tests use CGO_ENABLED=0; race tests use CGO_ENABLED=1.
- Library: return errors, never log. No application policy (shortcuts, which outputs to cover, when to lock).
- Owner goroutine: only the reader, the epoll waker and clipboard read-cancel callbacks (which post fd-less events only) run concurrently; all state changes happen in `Dispatch` on the caller's goroutine.
- Zero allocations in steady state (dispatch, present, release, key). Guard every hot path with a `TestAlloc*` test using `testing.AllocsPerRun`; `make perf-check`, run from the repository root, runs them.
- Mockery v3 testify generated mocks only; no handwritten fakes/stubs/spies. Public interfaces get mocks in `mocks/` (package `waylandmocks`); unexported seams get same-package `*_mock_test.go`. Add `.mockery.yml` entries and run `make mocks` then `make mocks-check` from the repository root.
- Secrets never become `string`, never reach logs, errors or `KeyEvent.Text`; scratch buffers are wiped after use.
- Signed conventional commits only. No push, tag or release without authorization.
- Import `bnema.dev/go-wayland-bindings/client/wayland` as `wlproto`: `wayland` is this module. Generated mocks are the exception, Mockery names their imports.
- Checks run from the repository root: `make check MODULES=wayland`, `make race MODULES=wayland`, and `make e2e` for the headless tests.
- This module depends on no other libnefer module; committed `go.mod` never contains `replace`.

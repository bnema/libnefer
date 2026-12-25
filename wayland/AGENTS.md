# Repository rules

- Go 1.27 only. Build and test with CGO_ENABLED=0; race tests need CGO_ENABLED=1.
- Library: return errors, never log. No application policy (shortcuts, which outputs to cover, when to lock).
- Owner goroutine: all state changes happen in `Dispatch` on the caller's goroutine. Only the reader, the epoll waker and clipboard read-cancel callbacks (which post fd-less events only) run concurrently.
- No allocation in steady state (dispatch, present, release, key). Guard every hot path with a `TestAlloc*` test using `testing.AllocsPerRun`; `make perf-check` runs them.
- Use Mockery v3 testify mocks: no handwritten fakes, stubs or spies. Mocks of public interfaces go in `mocks/` (package `waylandmocks`), those of unexported seams in same-package `*_mock_test.go`. Declare them in `.mockery.yml`.
- Secrets never become `string` and never reach logs, errors or `KeyEvent.Text`. Wipe scratch buffers after use.
- Signed conventional commits only. No push, tag or release without authorization.
- Import `bnema.dev/go-wayland-bindings/client/wayland` as `wlproto`, since `wayland` is this module. Generated mocks name their own imports.
- This module depends on no other libnefer module. The committed `go.mod` never contains `replace`.

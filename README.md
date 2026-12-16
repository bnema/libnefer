# libnefer

A Go client for one [NeferWL](https://git.bnema.dev/neferwl) control session.
It reads state, runs catalogue actions, injects keyboard, pointer and swipe
input, and captures screenshots over the session's control socket. MIT licensed.

## Install

```sh
go get bnema.dev/libnefer
```

Requires Go 1.27.

## Example

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/unixsock"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The session id is explicit; the socket is found under $XDG_RUNTIME_DIR.
	c, err := unixsock.Dial(ctx, "demo")
	if err != nil {
		log.Fatal(err) // control.ErrSessionNotFound when the session is absent
	}
	defer c.Close()

	st, err := c.State(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("output:", st.Output, "windows:", len(st.Windows))

	if _, err := c.Type(ctx, "hello", control.Wait(control.Presented)); err != nil {
		log.Fatal(err)
	}

	shots, err := c.Shot(ctx, nil, true, 5*time.Second) // all outputs, PNG bytes inline
	if err != nil {
		log.Fatal(err)
	}
	for _, s := range shots {
		fmt.Println(s.Output, s.Path, len(s.PNG))
	}
}
```

Requests take options: `control.Wait(level)`, `control.WithUntil(u)`,
`control.Timeout(d)`, `control.Target(mark)` (for `Do`) and `control.WithShot(outputs...)`.
A server-side failure is returned as an error that matches a sentinel with
`errors.Is` (`ErrTimeout`, `ErrNoTarget`, `ErrUnknownCommand`, ...). A `timeout`
also returns the partial `Reply`; the action may have run.

## Layout

- `control`: wire types, errors, wait levels, the `Transport` and `Dialer`
  ports and the `Client`. It does not import `net`.
- `control/unixsock`: the adapter that speaks JSON lines over the unix socket.
- `control/controltest`: an in-process fake control server for tests.

## Scope

In scope: `hello`, `query state`, `do`, `inject` (key, press, release, type,
pointer, swipe) and single `shot` captures, with wait levels and `until`
predicates.

Not in scope: session lifecycle (`neferwl session new` and `rm`), admin
commands and `quit` (`Do` refuses them with `ErrNotAllowed`), continuous
capture, runtime output management and event streams.

## Safety

- The session id is always explicit and validated (`[a-z0-9-]`, 1 to 32
  characters). `NEFERWL_SESSION`, `NEFERWL_CONTROL` and `WAYLAND_DISPLAY` are
  never read.
- The only environment variable read is `XDG_RUNTIME_DIR`; override it with
  `control.WithRuntimeDir`. An empty value is `ErrSessionNotFound`.
- Requests are never retried or re-sent on another connection.
- After a transport or protocol error (wrong reply id, malformed or oversized
  line, I/O failure, context cancellation mid-request) the client closes and
  every later call returns `ErrClosed`.
- A server that does not answer `hello` with `v: 1` is refused before any other
  request is written.
- Inputs are checked before sending: combo at most 256 bytes, text at most 4096
  runes, 3 or 4 swipe fingers, known directions and buttons, timeout at most 5
  minutes.

## Testing

`controltest.NewServer(t, id)` starts a fake server on a real unix socket under
a temporary runtime directory. Pass `server.RuntimeDir()` to
`control.WithRuntimeDir`. Script replies with `Handle`, replay recorded wire
files with `Replay`, inspect what the client sent with `Requests()`, and
simulate failures with `Behavior` (delay, wrong id, garbage, silence).

The port mocks in `internal/mocks` are generated with mockery:

```sh
make mocks
make check   # vet, staticcheck, tests, mock and fake checks
make race
```

## License

MIT, see [LICENSE](LICENSE).

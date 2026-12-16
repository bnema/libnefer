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

	// All outputs. The PNG files are written by the session; Path names them.
	shots, err := c.Shot(ctx, nil, false, 5*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	for _, s := range shots {
		fmt.Println(s.Output, s.Path)
	}
}
```

`Do` and the input methods (`Key`, `Press`, `Release`, `Type`, `PointerMove`,
`PointerClick`, `PointerDown`, `PointerUp`, `Swipe`) take options:
`control.Wait(level)`, `control.WithUntil(u)`, `control.Timeout(d)`,
`control.WithShot(outputs...)` and, for `Do` only, `control.Target(mark)`. An
option that is given is always validated: an empty `Wait`, `WithUntil` or
`Target`, or a zero `Timeout`, is an error, not a default.

Those methods return the `Reply` together with an error when the server
refuses or times out. A failure is an error that matches a sentinel with
`errors.Is` (`ErrTimeout`, `ErrNoTarget`, `ErrUnknownCommand`, ...). A
`timeout` also returns the partial `Reply` (state, diff, late windows): the
action may have run, so check the state before retrying.

`Shot(ctx, outputs, inline, timeout)` returns the shots and an error, not a
`Reply`. On success it returns every shot. When the server answers with a
failure (`timeout`, `capture-failed`, ...), it returns the error together with
whatever shots that reply carried, which may be a partial set; after a
transport or protocol error it returns none. With `inline` set the PNG bytes
are in `Shot.PNG`; without it only the files are written and `Shot.Path` names
them. To capture as part of an action, use `WithShot` and read `Reply.Shots`.

Errors are checked in this order: argument validation (`ErrInvalidArgument`,
`ErrNotAllowed`) before anything is sent; then the client state (`ErrClosed`)
and the call's context; then transport and protocol failures; then the
server's own error code.

## Layout

- `control`: wire types, errors, wait levels, the `Transport` and `Dialer`
  ports and the `Client`. It does not import `net`.
- `control/unixsock`: the adapter that speaks JSON lines over the unix socket.
- `control/controltest`: an in-process fake control server for tests.
- `examples/headless-editor`: a program that drives nvim in an isolated
  headless session.

## Headless proof

`examples/headless-editor` starts its own isolated NeferWL session, opens nvim
inside foot, types a line, captures the screen, saves and quits, then prints one
JSON line and writes the capture as a PNG. It exits 1 if the saved text is wrong
or the capture has too few colours.

It needs `neferwl` (or `NEFERWL_BIN`), `foot`, `nvim` and a Vulkan device.

    go run ./examples/headless-editor -out /tmp/headless-editor.png
    make e2e

The session is created and removed with the `neferwl session new` and
`session rm` commands, under a temporary directory in `/tmp`. The user's own
desktop and runtime directory are not touched. `make e2e` runs the same flow as
tests, plus a timeout case and a compositor crash case. CI does not run them.

## Limits

A reply line is capped at 1 MiB. Inline PNGs are base64 text on the wire, so a
single inline capture of a large output can exceed the cap. An oversize reply
is `ErrProtocol` and the client is closed. Prefer captures without `inline`
and read the files at `Shot.Path`, or capture one small output at a time.
A request line is capped at 1 MiB as well, and is refused with
`ErrInvalidArgument` before it is sent.

## Scope

In scope: `hello`, `query state`, `do`, `inject` (key, press, release, type,
pointer, swipe) and single `shot` captures, with wait levels and `until`
predicates.

Not in scope: session lifecycle (`neferwl session new` and `rm`), admin
commands and `quit` (`Do` refuses them with `ErrNotAllowed`), continuous
capture, runtime output management and event streams.

## Safety

- The session id is always explicit and validated: 1 to 32 characters from
  `[a-z0-9-]`, and it does not start with `-`. `NEFERWL_SESSION`,
  `NEFERWL_CONTROL` and `WAYLAND_DISPLAY` are never read.
- The only environment variable read is `XDG_RUNTIME_DIR`; override it with
  `control.WithRuntimeDir`. The directory must be absolute
  (`ErrInvalidArgument` otherwise) and an empty value is `ErrSessionNotFound`.
- The runtime directory is the trust boundary. It must belong to your user and
  be private to it, as `$XDG_RUNTIME_DIR` is. Below it, the `neferwl`,
  `sessions` and session directories and the socket node must exist and must
  not be symbolic links; otherwise the call fails with `ErrSessionNotFound`
  and names the reason. The check runs before dialing and is not atomic with
  it, so it does not protect against another process that can write in that
  directory.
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

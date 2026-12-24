# libnefer

Go libraries for the Nefer apps, MIT licensed. Each module is versioned on its
own and brings only its own dependencies.

| Module | What it is |
|---|---|
| `bnema.dev/libnefer` | Client for one [NeferWL](https://git.bnema.dev/neferwl) control session, described below |
| [`bnema.dev/libnefer/ai`](ai/README.md) | Claude and ChatGPT chat, transcription and OAuth login |
| [`bnema.dev/libnefer/mux`](mux/README.md) | Building blocks for terminal multiplexers: pane layout, programs on a pseudo-terminal, detection of agent CLIs, private local sockets, SSH and QUIC connections |
| [`bnema.dev/libnefer/vt`](vt/README.md) | Terminal output parser with screen state, scrollback and ANSI or HTML rendering |
| [`bnema.dev/libnefer/wayland`](wayland/README.md) | Wayland client toolkit: connection, outputs, surface roles, seat, DMA-BUF presentation and capture |
| [`bnema.dev/libnefer/gui`](gui/README.md) | Immediate-mode GUI styled with CSS and drawn with Vulkan, with a host for `wayland` surfaces |

The control client reads state, runs catalogue actions, injects keyboard,
pointer and swipe input, and captures screenshots over the session's control
socket.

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
and `control.WithShot(outputs...)`. For `Do` only, `control.Target(mark)`
selects a window by mark and `control.TargetWindow(id)` selects it by ID
(`id:N` on the wire). A zero ID or combining the two target options returns
`ErrInvalidArgument`. An empty `Wait`, `WithUntil` or `Target`, or a zero
`Timeout`, is an error, not a default.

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

## State geometry

- `Output.X`, `Y`, `Width` and `Height` describe the output in the global
  logical layout. `Output.Scale` gives its scale factor.
- `Window.Rect` is the floating window's rectangle, or `nil` if absent.
  Tiled window rectangles live in `Workspace.Columns[].Windows` instead.
- `Workspace.Overflow` gives the overflow mode and `Workspace.Cover` gives the
  active fullscreen window ID (0 for none). Each `Column` has `Tabbed` and
  `Active` (the 1-based visible tab, or 0 when not tabbed); each `Tile` has a
  window `ID`. Rectangles for floats, columns and tiles use output-local
  logical pixels (`X`, `Y`, `Width`, `Height`).

A server without geometry leaves these fields at zero (and `Rect` nil). Check
`Output.Scale > 0` or `Width > 0` before using the geometry.

`State.Raw` retains the full JSON, including fields outside the typed subset.

## Follow state

`unixsock.Subscribe` opens the session's state stream (it needs the `read`
capability). `Next` returns one event at a time; there are no goroutines and no
channels.

```go
sub, err := unixsock.Subscribe(ctx, "demo")
if err != nil {
	log.Fatal(err) // ErrForbidden, ErrBusy, ErrBadRequest (older server), ...
}
defer sub.Close()

for {
	ev, err := sub.Next(ctx)
	if err != nil {
		log.Fatal(err) // ctx error, ErrClosed, or a terminal error
	}
	switch ev.Kind {
	case control.EventReset: // full state
	case control.EventState: // ev.Changed says which areas moved
	case control.EventLocked, control.EventDisconnected: // state is stale
	case control.EventEnd: // the server ended the subscription (ev.Err)
	}
}
```

Event kinds:

- `EventReset`: a full state, the first event of every connection and the
  first after a lock.
- `EventState`: a new state; `Prev` is the previous state event's `Rev` and
  `Changed` is a set of `ChangeFocus`, `ChangeWindow`, `ChangeWorkspace`,
  `ChangeGeometry` and `ChangeOther` (unknown names map to `ChangeOther`).
- `EventLocked`: the desktop is locked; revisions stand still until the next
  reset.
- `EventDisconnected`: the stream was lost (`Err` is the cause). The next call
  reconnects.
- `EventEnd`: the server ended the subscription (`Err` is its `*Error`). It is
  terminal.
- `EventInput`: non-control user input, from physical devices, Wayland
  virtual devices, or text an input method commits (not its preedit).
  When the server advertises `"input-virtual"`, `Event.Virtual` distinguishes
  virtual input from plain (physical) input; without that token, `Virtual`
  is always false and plain input may come from virtual devices.
  Control-socket injection (`Key`, `Type`, `PointerMove`, …) never produces
  it, even when an input method commits text for injected keys. The server
  coalesces it to at most one event per 100 ms per source (physical, virtual)
  and sends none while the desktop is locked or without `read`. It carries no key, text or pointer
  data, no `Rev` and no `State`; it does not change `Current()`, and `WaitRev`
  skips it.

`c.Hello().Events` lists the stream event kinds the server supports. The list
does not depend on the caller's capabilities. `nil` means an older server that
does not send it; an empty list means a server without subscriptions. Check
for `"input"` before relying on `EventInput`:

```go
if slices.Contains(c.Hello().Events, "input") {
	// EventInput is available
}
```

Use `c.Hello().TagsVirtualInput()` to check for `"input-virtual"`.
`unixsock.Subscribe` sends `subscribe` directly and does not perform a hello
handshake, so this check uses a separate control client.

Staleness is explicit. `Current()` returns the last state, its revision and
`fresh`, which is false before the first reset and after a lock or a
disconnection, until the next reset. `Event.State` and `Current()` share the
same read-only state. A gap in revisions (`Skipped() > 0`) means the server
coalesced states for a slow reader; it is not an error. `Event.Restarted` marks
a reset whose revision is below the last one seen. It is best effort, because
the wire carries no session epoch: treat any reset that follows
`EventDisconnected` as voiding earlier revisions.

`Reply.Rev` is the revision of the state a reply saw (absent without `read`).
`sub.WaitRev(ctx, rep.Rev)` returns the first reset or state event whose
revision is at least that. A lock, a disconnection or a restart before then is
reported with `ErrStale`; a cancelled context returns `ctx.Err()` and the
subscription stays usable.

After a loss, `Next` reconnects with exponential backoff, by default 100 ms
doubling up to 5 s, 10 attempts (`WithBackoff(initial, max, attempts)`; 0
attempts disables it). The budget is cleared only once a connection is
confirmed: it delivered a reset followed by a valid state or locked line, or it
stayed up for at least the maximum backoff after its reset. A reset alone does
not clear it, so a server that keeps sending invalid lines ends with
`ErrReconnect` (wrapping the last error, `ErrProtocol` for malformed streams).
Other terminal errors are `ErrForbidden`, `ErrBadRequest`,
`ErrInvalidArgument` (all returned as they are), `ErrProtocol` from a malformed
ack (unwrapped), the server's `*Error` after `EventEnd`, and `ErrClosed` after
`Close`. Call `Next` promptly: the
server drops a subscriber it cannot write to for 2 seconds, and the
subscription recovers with a reset.

`Next`, `WaitRev` and `Current` are for one goroutine at a time; `Close` may be
called from any goroutine and interrupts a blocked `Next`.

Footprint: no goroutines; up to three line-sized buffers (at most 1 MiB each,
kept at their largest size: the line buffer, the raw state of the reused event
line and the raw copy in the last state), the 16 KiB reader, and one last state. The adapter reads lines without allocating and decodes an event
line without a per-line allocation; `Next` then decodes the full `State` of
each event, which allocates in proportion to the state.

`examples/follow-state` prints the events of a session.

## Layout

- `control`: wire types, errors, wait levels, the `Transport`, `Dialer`,
  `Stream` and `StreamDialer` ports, the `Client` and the `Subscription`. It
  does not import `net`.
- `control/unixsock`: the adapter that speaks JSON lines over the unix socket,
  for requests and for the event stream.
- `control/controltest`: an in-process fake control server for tests.
- `session`: starts and removes isolated NeferWL sessions.
- `examples/follow-state`: a program that prints a session's state and input
  events.
- `examples/headless-editor`: a program that drives nvim in an isolated
  headless session.

## Headless proof

`examples/headless-editor` starts its own isolated NeferWL session with
`session.Start`, opens nvim inside foot, types a line, captures the screen,
saves and quits, then prints one JSON line and writes the capture as a PNG.
It exits 1 if the saved text is wrong or the capture has too few colours.

It needs `neferwl` (or `NEFERWL_BIN`), `foot`, `nvim` and a Vulkan device.

    go run ./examples/headless-editor -out /tmp/headless-editor.png
    make e2e

The session is created and removed with the `neferwl session new` and
`session rm` commands under a private temporary root in `/tmp`. The helper
redirects `HOME`, `XDG_RUNTIME_DIR`, `XDG_STATE_HOME`, `XDG_CONFIG_HOME`,
`XDG_CACHE_HOME` and `XDG_DATA_HOME` into that root. The CLI inherits the other
environment variables except `WAYLAND_*`, `NEFERWL_*`, `DISPLAY` and
`DBUS_SESSION_BUS_ADDRESS`. Unless `session.Options.Bin` is set, the helper
uses `NEFERWL_BIN` or, if unset or empty, looks for `neferwl` on `PATH`. This
is not a security sandbox.

`make e2e` runs the same flow as tests, plus a timeout case and a compositor
crash case. CI does not run them.

## Limits

A reply line is capped at 1 MiB. Inline PNGs are base64 text on the wire, so a
single inline capture of a large output can exceed the cap. An oversize reply
is `ErrProtocol` and the client is closed. Prefer captures without `inline`
and read the files at `Shot.Path`, or capture one small output at a time.
A request line is capped at 1 MiB as well, and is refused with
`ErrInvalidArgument` before it is sent. Event lines have the same 1 MiB cap; a
longer one is `ErrProtocol` and the stream is dropped.

## Scope

In scope: `hello`, `query state`, `do`, `inject` (key, press, release, type,
pointer, swipe), single `shot` captures and `subscribe` (the state stream),
with wait levels and `until` predicates; isolated session lifecycle through
the `neferwl session new` and `rm` commands (`session`).

Not in scope: admin commands and `quit` (`Do` refuses them with
`ErrNotAllowed`), continuous capture, runtime output management and typed
per-change diffs.

## Safety

- The control client always takes an explicit, validated session id: 1 to 32
  characters from `[a-z0-9-]`, and it does not start with `-`. The client does
  not read `NEFERWL_SESSION`, `NEFERWL_CONTROL` or `WAYLAND_DISPLAY`.
- The control client reads only `XDG_RUNTIME_DIR` from the environment;
  override it with `control.WithRuntimeDir`. The directory must be absolute
  (`ErrInvalidArgument` otherwise) and an empty value is `ErrSessionNotFound`.
- The runtime directory is the trust boundary. It must belong to your user and
  be private to it, as `$XDG_RUNTIME_DIR` is. Below it, the `neferwl`,
  `sessions` and session directories and the socket node must exist and must
  not be symbolic links; otherwise the call fails with `ErrSessionNotFound`
  and names the reason. The check runs before dialing and is not atomic with
  it, so it does not protect against another process that can write in that
  directory.
- Requests are never retried or re-sent on another connection. A
  subscription only ever re-sends `subscribe`; it holds no transport and never
  re-sends a request or input.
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

The default hello has no `events` list, so it looks like an older server
(`Hello().Events` is `nil`). To test `EventInput` handling, script a hello
that lists the events:

```go
server.Handle(control.OpHello, func(control.Request) control.Reply {
	return control.Reply{OK: true, V: 1, Events: []string{"state", "input"}}
})
```

`server.ReplayStream(paths...)` serves subscriptions from stream scripts, one
scripted connection per subscribe request. The fixtures in
`control/testdata/stream` are authored from the NeferWL docs, not recorded; the
format (`# connect`, a reply line, event lines, `# drop` or `# hold`) is
described in `control/testdata/stream/README`.

The port mocks in `internal/mocks` are generated with mockery:

```sh
make mocks
make check   # format, vet, staticcheck, tests, coverage, fake, mock and allocation checks
make race
```

`make check` fails when the tests of a module cover one of its packages over 0.5
point less than its entry in `<module>/coverage.baseline`, measured without GPU,
compositor or display. After adding or removing a package or tests, run
`make coverage-update` and commit the result.

Run `make e2e` before each tag. It needs `neferwl` (or `NEFERWL_BIN`), `foot`,
`nvim`, `glslc`, a Vulkan device, the Vulkan validation layer (for `gui`),
`/dev/udmabuf` and a render node (set `RENDER_NODE` when the machine has
several), and fails on any skip not listed in `scripts/e2e-skips.txt`.

## License

MIT, see [LICENSE](LICENSE).

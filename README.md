# libnefer

![libnefer](docs/brand/libnefer.png)

Go libraries for Wayland apps, terminals and AI clients. Each module has its own
version and dependencies.

| Module | Use it to |
|---|---|
| `bnema.dev/libnefer` | Control a [NeferWL](https://git.bnema.dev/neferwl) session: state, actions, input, screenshots |
| [`bnema.dev/libnefer/gui`](gui/README.md) | Build a GUI in Go, styled with CSS and drawn with Vulkan |
| [`bnema.dev/libnefer/wayland`](wayland/README.md) | Open Wayland surfaces, read input, present buffers, capture windows |
| [`bnema.dev/libnefer/vt`](vt/README.md) | Parse terminal output, keep scrollback, render to ANSI or HTML |
| [`bnema.dev/libnefer/mux`](mux/README.md) | Build a terminal multiplexer: panes, PTYs, sockets, SSH, QUIC |
| [`bnema.dev/libnefer/ai`](ai/README.md) | Chat and transcribe with a Claude or ChatGPT subscription |

The rest of this page covers the NeferWL client.

## Install

```sh
go get bnema.dev/libnefer
```

Requires Go 1.27 and a running NeferWL session.

## Control a session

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

	c, err := unixsock.Dial(ctx, "demo") // session id
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	st, err := c.State(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(st.Output, len(st.Windows), "windows")

	if _, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Settled)); err != nil {
		log.Fatal(err)
	}
	if _, err := c.Type(ctx, "hello", control.Wait(control.Presented)); err != nil {
		log.Fatal(err)
	}

	shots, err := c.Shot(ctx, nil, false, 5*time.Second) // nil: every output
	if err != nil {
		log.Fatal(err)
	}
	for _, s := range shots {
		fmt.Println(s.Output, s.Path) // PNG written by the session
	}
}
```

## Packages

| Package | Use it to |
|---|---|
| `control` | Types, options and errors of the client |
| `control/unixsock` | Connect: `Dial` for requests, `Subscribe` for state events |
| `control/controltest` | Test your code against a fake session |
| `session` | Start and remove an isolated headless session |

Full reference: `go doc -all bnema.dev/libnefer/control`.

## Pitfalls

- After `ErrTimeout`, the action may have run. Check the state before you retry.
- A transport or protocol error closes the client: dial again.
- An inline screenshot of a large output can exceed the 1 MiB reply limit. Read
  the file at `Shot.Path` instead.
- Call `Subscription.Next` promptly: the server drops a subscriber it cannot write
  to for 2 seconds. `Next` then reconnects and returns a full state.
- After `EventLocked` or `EventDisconnected`, the last state is stale until the
  next `EventReset`.

## Examples

```sh
go run ./examples/follow-state -session demo                      # print events
go run ./examples/headless-editor -out /tmp/headless-editor.png   # drive nvim in a headless session
```

`headless-editor` needs `neferwl`, `foot`, `nvim` and a Vulkan device.

## License

[MIT](LICENSE). Contributors: read [AGENTS.md](AGENTS.md).

[ATON](https://git.bnema.dev/aton) icon by bnema, adapted for this README under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

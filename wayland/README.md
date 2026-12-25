# wayland

`bnema.dev/libnefer/wayland` is a Wayland client library for Go: outputs, surfaces,
input, clipboard, DMA-BUF presentation and capture. It does not render. No cgo.

> [!WARNING]
> Early development: expect bugs and breaking changes.

## Requirements

- Linux, and Go 1.27.
- For surfaces, a compositor with linux-dmabuf v4 and linux-drm-syncobj. Layer
  surfaces also need wlr-layer-shell.
- `libxkbcommon` at runtime for keyboard input.

## Install

```sh
go get bnema.dev/libnefer/wayland
```

## Open a layer surface

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"

	"bnema.dev/libnefer/wayland"
)

type handler struct {
	wayland.NopHandler // implement only what you need
	closed             bool
}

func (h *handler) Configure(id wayland.SurfaceID, width, height int32) {
	log.Println("surface is presentable:", width, height)
}

func (h *handler) Closed(wayland.SurfaceID) { h.closed = true }

func (h *handler) Error(err error) { log.Println(err) }

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	conn, err := wayland.Connect(ctx, "")
	if err != nil {
		return err
	}
	defer conn.Close()

	surf, err := conn.NewLayerSurface(wayland.LayerConfig{Level: wayland.LayerTop, Width: 240, Height: 90})
	if err != nil {
		return err
	}
	defer surf.Close()

	h := &handler{}
	for !h.closed {
		select {
		case <-conn.Wake():
			if err := conn.Dispatch(h); err != nil {
				return err
			}
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}
```

Nothing shows until you present a buffer. Allocate and draw DMA-BUFs, then call
`Surface.ImportBuffer`, `ImportTimeline` and `Present`. After `Frame`, you may
present again.

## Popups

`Conn.NewPopup` opens a menu or tooltip on a surface. A grab needs the `Serial` of
the `PointerEvent` that opened it. Close the popup on `PopupDone`, and always
before its parent.

## Capture

The [capture](docs/capture.md) package lists windows and captures a window or an
output.

## Pitfalls

- Use the connection, surfaces and seat from the goroutine that calls `Dispatch`.
  Never call `Dispatch` from a handler.
- Event pointers and `KeyEvent.Text` are valid only during the callback.
- `Closed` does not close the surface: call `Surface.Close`.
- The compositor can change its DMA-BUF preference at any time. See
  "Rebuilding" in `go doc bnema.dev/libnefer/wayland`.

## License

[MIT](LICENSE)

# Toplevel and output capture

`bnema.dev/libnefer/wayland/capture` lists windows (toplevels) and captures one
frame of a window or an output into shared memory. The cursor is never included.
A window capture leaves out overlays drawn over it.

Frames are `argb8888` or `xrgb8888`. Continuous capture and DMA-BUF are not
provided.

## List and capture a window

```go
package main

import (
	"context"
	"fmt"
	"log"

	"bnema.dev/libnefer/wayland"
	"bnema.dev/libnefer/wayland/capture"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	conn, err := wayland.Connect(ctx, "")
	if err != nil {
		return err
	}
	defer conn.Close()

	lister, err := capture.NewLister(conn)
	if err != nil {
		return err
	}
	defer lister.Close()
	capturer, err := capture.NewCapturer(conn, lister, nil)
	if err != nil {
		return err
	}
	defer capturer.Close()

	if err := conn.Roundtrip(); err != nil { // receive the current windows
		return err
	}
	if err := lister.Dispatch(); err != nil {
		return err
	}
	toplevels := lister.Toplevels()
	if len(toplevels) == 0 {
		return fmt.Errorf("no window listed")
	}
	target := toplevels[0] // copy it: Capture replaces the slice

	var frame capture.Frame // reuse it for the next captures
	if err := capturer.Capture(ctx, target, &frame); err != nil {
		return err
	}
	fmt.Println(target.AppID, target.Title, frame.Width, frame.Height, len(frame.Pix))
	return nil
}
```

To follow windows that open later, call `Lister.Dispatch` when `Lister.Changed`
fires, and keep dispatching the connection.

## Capture an output

```go
package main

import (
	"context"
	"fmt"
	"log"

	"bnema.dev/libnefer/wayland"
	"bnema.dev/libnefer/wayland/capture"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	conn, err := wayland.Connect(ctx, "")
	if err != nil {
		return err
	}
	defer conn.Close()

	capturer, err := capture.NewOutputCapturer(conn, nil)
	if err != nil {
		return err
	}
	defer capturer.Close()

	var frame capture.Frame
	for _, out := range conn.Outputs() {
		if err := capturer.Capture(ctx, out.Global, &frame); err != nil {
			return err
		}
		fmt.Println(out.Name, frame.Width, frame.Height, frame.Stride)
	}
	return nil
}
```

`Capture` dispatches connection events while it waits. Pass a `wayland.Handler` to
the constructor to receive them; nil discards them.

## Errors

Match them with `errors.Is`.

| Error | Meaning |
|---|---|
| `ErrUnsupported` | The compositor lacks a protocol or a usable buffer format |
| `ErrDenied` | The compositor refused the capture |
| `ErrGone` | The window or output is closed or unknown |
| `ErrStopped` | The compositor stopped the session; the source still exists |
| `wayland.ErrClosed` | The capturer is closed |
| `ctx.Err()` | The context ended first |

## NeferWL permissions

On the desktop and in persistent headless sessions, list your executable in
`/etc/neferwl/permissions`:

```sh
sudo neferwl permission add -- /usr/local/bin/myapp capture,windows
```

- Without `capture`, `Capture` returns `ErrDenied`.
- Without `windows`, the window list stays empty, with no error.
- A locked session or a sandboxed client cannot capture.
- Ephemeral headless sessions need no grant.

See [NeferWL permissions](https://git.bnema.dev/neferwl/src/branch/main/docs/permissions.md).

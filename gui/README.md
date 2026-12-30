# gui

A pure-Go GUI library for Linux Wayland apps. A view function builds each frame from your model, CSS styles it, and Vulkan draws it. No cgo.

> [!WARNING]
> Pre-1.0: the API can break between minor versions. There is no platform accessibility support.

## Install

```sh
go get bnema.dev/libnefer/gui
```

## A window with a counter

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/gui/host"
	"bnema.dev/libnefer/wayland"
)

type model struct{ count int64 }

func view(f *gui.Frame, m *model) {
	root := f.Root(gui.Inline("height:100%;background:#202020;color:#ffffff"))
	col := root.Column(gui.Inline("padding:16px;gap:8px"))
	col.TextInt("Count: ", m.count)
	button := gui.Inline("padding:8px;background:#2060c0")
	if col.Button("Add one", gui.Key("add"), button).Activated() {
		m.count++
	}
}

type app struct {
	wayland.NopHandler
	closed bool
}

func (a *app) Closed(wayland.SurfaceID) { a.closed = true }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	conn, err := wayland.Connect(ctx, "") // $WAYLAND_DISPLAY
	if err != nil {
		return err
	}
	defer conn.Close()
	surf, err := conn.NewToplevel("Counter", 320, 200)
	if err != nil {
		return err
	}
	s := host.NewSurface(conn, surf, host.Config{}, &model{}, view)
	defer s.Close()
	a := &app{}
	router := host.NewRouter(a)
	router.Add(s)
	for !a.closed {
		select {
		case <-ctx.Done():
			return nil
		case <-conn.Wake():
			if err := conn.Dispatch(router); err != nil {
				return err
			}
		case <-s.Wake(): // work finished on another goroutine
		case <-s.Timer(): // animation, delay or busy GPU
		}
		if err := s.Draw(); err != nil {
			return err
		}
	}
	return nil
}
```

## Requirements

For `NewRenderer` and `host`, on Linux:

- Go 1.27, `libvulkan.so.1` and TrueType or OpenType fonts.
- A GPU that exports DMA-BUF and supports DRM syncobj timelines, on Linux 6.6 or later.
- A compositor with linux-dmabuf and linux-drm-syncobj. Fractional scaling also needs viewporter.
- No X11 and no software rendering.

## Packages

| Package | Use it to |
|---|---|
| `gui` | Write views; drive a `Renderer` with your own Wayland client ([runtime](docs/runtime.md)) |
| `gui/host` | Show a view on a [`wayland`](../wayland/README.md) window, layer or lock surface |
| `gui/motion` | Choose effects, curves and springs for [animations](docs/motion.md) |
| `gui/guitest` | Test views without a GPU or compositor |

A game or another program with its own Vulkan device draws the frames itself, on Windows too: see `NewDrawRenderer`.

Full reference: `go doc -all bnema.dev/libnefer/gui`.

## Pitfalls

- The window has no default background and text is black. Set both colors on the root.
- Give controls a `Key`. Without one, position and type identify them, so state moves when siblings change.
- `Node`, `Frame` and `Menu` values are valid only during the view call.
- Use a `Renderer` or `Surface` from one goroutine. Only the `Wake` channel is for others.

## Test a view

```go
r, err := guitest.NewRenderer(gui.RendererConfig{})
if err != nil {
	t.Fatal(err)
}
defer r.Close()
r.Resize(320, 200, 1)

var m model
var out gui.Output
r.Render(&out, &m, view)
r.Input(&gui.Input{Kind: gui.InputKey, Keysym: 0xff09, Pressed: true}) // Tab
r.Input(&gui.Input{Kind: gui.InputKey, Keysym: 0xff0d, Pressed: true}) // Enter
r.Render(&out, &m, view)
if m.count != 1 {
	t.Fatalf("count = %d", m.count)
}
```

## Examples

```sh
cd examples
go run ./demo    # document editor: split panes, tree, table, themes
go run ./motion  # animations, with sliders and slow motion
go run ./layer   # layer surface with click-through areas
go run ./lock    # session lock demo; authenticates nothing, read its header first
```

## Documentation

- [Controls](docs/controls.md), [layout](docs/layout.md), [CSS](docs/css.md) and [motion](docs/motion.md)
- [Runtime](docs/runtime.md): drive a `Renderer` without `host`
- [Performance](docs/performance.md) and [troubleshooting](docs/troubleshooting.md)

## License

[MIT](LICENSE). Third-party code and test fonts keep their own licenses.

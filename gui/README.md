# gui

A pure-Go GUI renderer for Linux: build your view from the current model, style it with CSS, and draw it with Vulkan into DMA-BUF buffers. Controls return events during the view call. No cgo required.

The renderer imports no Wayland library. Your application owns the Wayland client (connection, surface, linux-dmabuf feedback, buffer import, seat events) and drives a `Renderer`. [`bnema.dev/libnefer/wayland`](../wayland/README.md) is a client toolkit built for this, and the [`host`](#hosting-on-a-wayland-surface) subpackage joins the two.

> [!WARNING]
> **Early development.** Pre-1.0: expect bugs and breaking changes between minor versions. Platform accessibility is not connected.

## A small example

The view is plain Go. The model type is yours.

```go
type Model struct{ Count int }

view := func(f *gui.Frame, m *Model) {
	root := f.Root().Column()
	root.Text("Hello, Wayland!")
	if root.Button("Count", gui.Key("count")).Activated() {
		m.Count++
	}
	root.Text(fmt.Sprintf("Clicked %d times", m.Count))
}
```

The client loop, on one owner goroutine:

```go
r, err := gui.NewRenderer(gui.RendererConfig{MainDevice: dev, Formats: formats})
r.Resize(320, 200, 1)          // on configure and scale changes
r.Input(&gui.Input{...})  // for each pointer, key and focus event

var out gui.Output
if ok, err := r.Render(&out, &model, view); ok && err == nil {
	// import out.Planes as a wl_buffer when out.NewBuffer, attach with the
	// acquire/release points, commit
}
r.Released(buffer) // when out.ReleaseFD becomes readable
```

`RendererConfig.Styles` loads your own CSS; default styles work without it. `Renderer.SetStyles` and `SetTextLook` change the styles and the look of text while the window runs. See `ExampleRenderer` and [runtime](docs/runtime.md) for the full contract.

## Hosting on a Wayland surface

`bnema.dev/libnefer/gui/host` (package name `host`) hosts a `Renderer` on a `wayland` surface: it builds the renderer from dmabuf feedback, presents on frame callbacks, releases buffers and forwards input, the cursor and the input region. Apart from the `mocks` package, it is the only package here that imports `wayland`; programs that do not import it build without any Wayland code. The loop runs on one owner goroutine:

```go
conn, err := wayland.Connect(ctx, "")
if err != nil {
	return fmt.Errorf("connect: %w", err)
}
defer conn.Close()
surf, err := conn.NewLayerSurface(wayland.LayerConfig{Level: wayland.LayerTop, Width: 240, Height: 90})
if err != nil {
	return fmt.Errorf("layer surface: %w", err)
}
s := host.NewSurface(conn, surf, host.Config{InputRegion: true}, &model, view)
defer s.Close()
router := host.NewRouter(app) // app: a wayland.Handler for the events no surface takes
router.Add(s)
for {
	select {
	case <-conn.Wake():
		if err := conn.Dispatch(router); err != nil {
			return fmt.Errorf("dispatch: %w", err)
		}
	case <-s.Wake(): // the renderer has work (animations, async results)
	case <-s.Timer(): // a frame waits for a buffer or an animation deadline
	case <-ctx.Done():
		return nil
	}
	if err := s.Draw(); err != nil {
		return fmt.Errorf("draw: %w", err)
	}
}
```

`host.Config` hooks (`OnPointer`, `OnKey`, `OnInput`) let the app see or consume events first; `Surface.SetZoom` scales the view. Hosted surfaces watch their release eventfds under ids with the surface ID in the high 32 bits, so ids an app passes to `Conn.WatchFD` itself must fit in 32 bits: `Router` sends those to the app and drops unknown high-bit ids. Apps with their own build path can use the converters (`host.PointerInput`, `host.KeyInput`, `host.Cursor`, ...) alone.

## Testing views

`guitest.NewRenderer` returns a real `Renderer` that needs no GPU and no installed fonts (it embeds Noto Sans). Views are built, laid out and hit-tested as on screen, so tests can drive focus, keys and pointer input with `Input` and `Render` and check the model. It draws nothing: never hand its `Output` to a Wayland transport. See [runtime](docs/runtime.md#testing-without-a-gpu).

## Examples

[`examples/demo`](examples/demo) is a document workspace (toolbar, file tree sidebar, resizable editor/properties split, sortable 10 000-row files table, light and dark themes) in a Wayland window, hosted by `host`. [`examples/layer`](examples/layer) is a layer surface with a counter button, and [`examples/lock`](examples/lock) a session lock with a masked password field; the lock is a demo and authenticates nothing, so read its header before running it. The examples are their own module and always build against the code in this checkout:

```sh
cd examples && go run ./demo   # or ./layer, ./lock
```

## Requirements

Go 1.27, `libvulkan.so.1` and usable fonts. The GPU must export DMA-BUF and support DRM syncobj timelines (kernel 6.6 or later for eventfd waits). The compositor, reached through your Wayland client, must offer linux-dmabuf and linux-drm-syncobj; fractional scaling also needs viewporter. No X11 or software-rendering fallback.

```sh
go get bnema.dev/libnefer/gui
```

## Documentation

- [Controls](docs/controls.md) and [layout](docs/layout.md)
- [CSS properties and limitations](docs/css.md)
- [Runtime requirements and behavior](docs/runtime.md) and [troubleshooting](docs/troubleshooting.md)
- [Performance](docs/performance.md)

## Tests

`make check MODULES=gui`, from the repository root, needs no compositor and no GPU. `make e2e` adds the GPU tests, which need the Vulkan validation layer (`VK_LAYER_KHRONOS_validation`), and runs the layer and lock examples in a headless NeferWL; set `RENDER_NODE` when the machine has several render nodes.

## License

MIT, see [LICENSE](LICENSE). Third-party code and test fonts retain their own licenses and attribution.

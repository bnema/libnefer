# wayland

`bnema.dev/libnefer/wayland` is a Wayland client toolkit library for Go: connection, outputs, surface roles, seat and DMA-BUF presentation. It does not render and holds no application policy. No cgo required.

> [!WARNING]
> **Early development.** No release yet. Expect bugs and breaking changes.

## Requirements

- Linux, kernel 6.6 or newer (DRM syncobj eventfd).
- A compositor advertising `zwp_linux_dmabuf_v1` (v4) and `wp_linux_drm_syncobj_manager_v1`.
- `libxkbcommon` at runtime for keyboard input.

## Install

```sh
go get bnema.dev/libnefer/wayland
```

Requires Go 1.27. The package name is `neferclient`.

## Usage

The library does not render: the application allocates DMA-BUFs, draws into them and hands them to `Surface.ImportBuffer` and `Surface.Present` with explicit-sync points. The loop runs on one owner goroutine:

```go
conn, err := neferclient.Connect(ctx, "")
if err != nil {
	return fmt.Errorf("connect: %w", err)
}
defer conn.Close()
surf, err := conn.NewLayerSurface(neferclient.LayerConfig{Level: neferclient.LayerTop, Width: 240, Height: 90})
if err != nil {
	return fmt.Errorf("layer surface: %w", err)
}
defer surf.Close()
for {
	select {
	case <-conn.Wake():
		if err := conn.Dispatch(handler); err != nil { // handler: a neferclient.Handler
			return fmt.Errorf("dispatch: %w", err)
		}
	case <-ctx.Done():
		return nil
	}
}
```

The handler receives `Configure`, after which the surface is presentable, then `Frame` when the next `Present` is allowed. Embed `neferclient.NopHandler` to implement only the methods you need.

### Popups

`Conn.NewPopup` creates an `xdg_popup` on a layer surface, a toplevel or another popup: a menu or tooltip placed relative to an anchor rectangle of its parent. With `Grab` the popup takes the keyboard and the compositor dismisses it on a click outside; the grab needs the `PointerEvent.Serial` of the button press that opened it. The compositor can dismiss a popup at any time, so a handler must implement `PopupDone` (embedded `NopHandler` ignores it) and close the popup; close popups before their parent.

```go
func (h *handler) Pointer(ev *neferclient.PointerEvent) {
	if ev.Kind != neferclient.PointerButton || !ev.Pressed {
		return
	}
	popup, err := h.conn.NewPopup(neferclient.PopupConfig{
		Parent: h.bar, // a layer surface
		Place: neferclient.PopupPlacement{
			Anchor: neferclient.Rect{X: 100, Y: 0, Width: 24, Height: 30}, // on the parent, logical px
			Edge:   neferclient.EdgeBottom, Gravity: neferclient.EdgeBottomRight,
			Adjust: neferclient.AdjustSlideX | neferclient.AdjustFlipY,
			Width:  200, Height: 120,
		},
		Grab: true, Serial: ev.Serial,
	})
	if err != nil {
		h.err = err
		return
	}
	h.popup = popup // presentable after Configure, like any surface
}

func (h *handler) PopupDone(id neferclient.SurfaceID) {
	if h.popup != nil && h.popup.ID() == id {
		h.err = h.popup.Close()
		h.popup = nil
	}
}
```

`Surface.Reposition` moves a mapped popup (`xdg_wm_base` version 3).

### Toplevel and output capture

The `capture` package lists foreign toplevels and captures a single window without overlays via `capture.NewCapturer`, or a whole output by registry global via `capture.NewOutputCapturer`. Both copy into reusable shm frames without the cursor. On the NeferWL desktop and in persistent headless sessions, capture requires an unlocked session, an unsandboxed client, and a `capture` grant for its executable in `/etc/neferwl/permissions`; listing toplevels requires `windows`. See [docs/capture.md](docs/capture.md).

## License

MIT

# Runtime

For applications that drive a `Renderer` with their own Wayland client. [`host`](../README.md) does all of this for [`wayland`](../../wayland/README.md) surfaces.

## The loop

```go
r, err := gui.NewRenderer(gui.RendererConfig{MainDevice: dev, Formats: formats})
// configure or scale change:  r.Resize(width, height, scale)
// pointer, key, focus event:  r.Input(&ev)
// release eventfd readable:   r.Released(buffer)

// after any of those, a Wake or a timer:
var out gui.Output
ok, err := r.Render(&out, &model, view)
if ok {
	present(&out) // your code
}
```

`MainDevice` and `Formats` come from linux-dmabuf feedback; rebuild the renderer when they change. Call every method from one goroutine. Sizes and pointer positions are logical pixels; `Output` is in physical pixels. Nothing is drawn before the first `Resize`.

## Presenting a frame

You own the Wayland objects; the renderer owns the buffers and every file descriptor in `Output`. Duplicate a descriptor before passing it to code that closes it.

1. Stop watching and destroy the buffers in `Retired` and their release timelines, before the next `Render`.
2. When `NewBuffer`, import `Planes` as a `wl_buffer` and watch `ReleaseFD`.
3. When `NewTimelines`, import the `Release` timeline. Import `Acquire` once per renderer.
4. Attach the buffer with its acquire and release points, apply `Damage`, then commit.
5. Apply `Cursor`, and `InputRects` when `InputRectsChanged`.

Present at most one frame per frame callback. `Output` slices are valid until the next `Render`.

## When to render again

| Signal | What to do |
|---|---|
| `Input` returns true | `Render` |
| `Wake()` receives | `Render`; another goroutine finished work, such as a paste |
| `Pending()` is true | the GPU is busy: `Render` again in about 2 ms |
| `Deadline()` | arm a timer: tooltip, hover delay, animation or queued input |

An elapsed deadline stays reported until `Render` builds a frame. Arm its timer only when you can render, not while waiting for a frame callback or a free buffer.

## Input order

A frame takes one press and one release. A second one waits for the next frame, with everything behind it; so does input after an activation or `Focus`. Waiting input then applies to the new layout, so a click cannot hit a control that is gone.

If a view switches to content that only the next frame builds, call `HoldInput` so that later input waits for it.

Send `InputFocusOut` when focus leaves, and `InputReset` when you dropped events. Both discard waiting input.

## Focus

- Tab and Shift+Tab follow document order. A list, tree, table body or tab list is one stop.
- Keyboard focus matches `:focus-visible`; pointer focus does not.
- A press on a non-focusable spot clears focus, except inside a modal dialog. Escape clears keyboard focus.
- When the focused control is removed or disabled, nothing has focus.
- Enter activates on key press, Space on release.

From code, call `Renderer.Focus(key)`, or pass the `RequestFocus(true)` option for one frame only. Query with `FocusWithin`, `HitWithin` and `VisibleHeight`.

## Filtering input

`RendererConfig.Intercept` sees each event in order, just before the widgets. Return true to consume it. For example, keep typing out of a field that is scrolled off screen:

```go
if ev.Kind == gui.InputKey && r.FocusWithin("composer") {
	if shown, _ := r.VisibleHeight("composer"); shown == 0 {
		return true
	}
}
return false
```

## Zoom

Pass `Resize` the size divided by the zoom and the scale multiplied by it, and divide pointer positions by the zoom. When the zoom changes, call `RescalePointer(old / new)` before `Resize`, so that drags and waiting input stay under the pointer.

## Text look

`RendererConfig.Text` and `SetTextLook` set how text is drawn; `CellGrid.Text` does so for a grid. Layout and measured widths never depend on it. The zero `TextLook` blends in sRGB and keeps the font's shapes.

- `Thickness` from 0 to 1 moves blending to linear light: light text on dark gets heavier, dark text on light thinner. From 1 to 2 all text gets heavier.
- `Thickness` needs `Backdrop`, the color under the text. A cell with a `Bg` uses that instead.
- Outside grids, one `Backdrop` serves the whole window.
- `Hint` fits Latin, Greek and Cyrillic letters, digits and punctuation to whole pixels.

## Fonts

Fonts come from the XDG font directories, without fontconfig; user fonts win. Variable fonts follow CSS `font-weight`. `HasFamily` tells you whether a configured name is installed. Damaged fonts are skipped.

Text above 4096 physical pixels and glyphs larger than 1024 pixels are not drawn. Neither are glyphs beyond the capacity of the glyph cache in one frame.

## Testing without a GPU

`guitest.NewRenderer` returns the same `*gui.Renderer`, drawing nothing and using an embedded Noto Sans. Feed it with `Input`, call `Render` until it returns false (with a cap), then check your model. Its `Output` has no buffers to present.

Delays and animations follow `Deadline`: advance time with `testing/synctest`.

package host

import (
	"context"
	"time"

	nefergui "bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/wayland"
)

// The seams below are the parts of wayland and NeferGUI that Surface
// uses. They exist for tests; production code passes the concrete types.

// wlSurface is the part of *wayland.Surface that Surface drives.
type wlSurface interface {
	ID() wayland.SurfaceID
	Size() (w, h int32, scale float64)
	Feedback() *wayland.Feedback
	ImportBuffer(id uint64, b *wayland.Buffer) error
	DestroyBuffer(id uint64) error
	ImportTimeline(id uint64, fd int) error
	DestroyTimeline(id uint64) error
	DestroyImports() error
	Present(p *wayland.Present) error
	SetInputRegion(rects []wayland.Rect) error
	Close() error
}

// fdWatcher watches release eventfds; *wayland.Conn implements it.
type fdWatcher interface {
	WatchFD(fd int, id uint64) error
	UnwatchFD(fd int) error
}

// cursorSetter sets the pointer shape; *wayland.Seat implements it.
type cursorSetter interface {
	SetCursor(shape wayland.CursorShape) error
}

// clipboardSeat is the clipboard of *wayland.Seat that Clipboard wraps.
type clipboardSeat interface {
	SetClipboardText(text []byte) error
	ReadClipboardText(ctx context.Context, limit int, deliver func([]byte, error)) error
}

// renderer is the non-generic part of *nefergui.Renderer. Render is generic
// over the model, so Surface holds it separately: a
// newRenderer func(nefergui.RendererConfig) (renderer, func(*nefergui.Output) (bool, error), error)
// field builds both, and a render func(*nefergui.Output) (bool, error) field
// keeps the closure of the last build.
type renderer interface {
	Wake() <-chan struct{}
	Pending() bool
	Deadline() (time.Time, bool)
	Resize(width, height int, scale float64)
	Invalidate()
	Input(ev *nefergui.Input) bool
	Released(buffer uint64) error
	Close() error
}

var (
	_ wlSurface     = (*wayland.Surface)(nil)
	_ fdWatcher     = (*wayland.Conn)(nil)
	_ cursorSetter  = (*wayland.Seat)(nil)
	_ clipboardSeat = (*wayland.Seat)(nil)
	_ renderer      = (*nefergui.Renderer)(nil)
)

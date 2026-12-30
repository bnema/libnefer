package host

import (
	"errors"
	"fmt"
	"time"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/wayland"
)

// pendingRetry is how long Draw waits before retrying a frame that waits for
// the GPU (Renderer.Pending).
const pendingRetry = 2 * time.Millisecond

// Config sets up a [Surface].
type Config struct {
	// Renderer holds Styles, Text, Transparent, Clipboard and IME. MainDevice and
	// Formats come from the surface's dmabuf feedback. [NewClipboard] gives
	// the seat's clipboard.
	Renderer gui.RendererConfig
	// InputRegion forwards Output.InputRects to the surface when they change.
	InputRegion bool
	// Zoom is the initial zoom; 0 means 1.
	Zoom float64
	// OnPointer and OnKey see each raw event first; true means consumed (not
	// sent to gui).
	OnPointer func(*wayland.PointerEvent) bool
	OnKey     func(*wayland.KeyEvent) bool
	// OnInput sees each converted event that is about to reach gui; true
	// requests a redraw. The event is delivered either way.
	OnInput func(*gui.Input) bool
}

// Surface hosts one wayland surface and the gui renderer that draws
// model with view on it. It builds the renderer once the surface is
// configured and has dmabuf feedback, rebuilds it when the feedback changes,
// presents at most one frame per frame callback and returns release eventfds
// to the renderer.
//
// All methods run on the connection's owner goroutine. Event methods store
// their first error; the next [Surface.Draw] returns it.
type Surface[T any] struct {
	conn   fdWatcher
	cursor cursorSetter
	surf   wlSurface
	cfg    Config

	// newRenderer builds a renderer and its render closure; render keeps the
	// closure of the last build.
	newRenderer func(gui.RendererConfig) (renderer, func(*gui.Output) (bool, error), error)
	render      func(*gui.Output) (bool, error)

	r           renderer
	fb          *wayland.Feedback // feedback r was built from
	out         gui.Output
	damage      []wayland.Rect
	buf         wayland.Buffer  // reused: passed through an interface
	pres        wayland.Present // reused: passed through an interface
	live        map[uint64]int  // buffer → watched release fd
	haveAcquire bool
	configured  bool
	canPresent  bool
	stalled     bool // the gate is open but the last Render built nothing
	zoom        float64
	styles      *string // of SetStyles; nil before it
	timer       *time.Timer
	in          gui.Input // reused: passed through an interface
	mods        gui.Modifiers
	inside      bool                // the pointer is over the surface
	want        wayland.CursorShape // shape of the last presented frame
	sent        wayland.CursorShape // shape last sent to the seat
	region      []wayland.Rect
	err         error
}

// NewSurface hosts surf. The renderer is built later, from the first
// configure with dmabuf feedback; until then Renderer and Wake return nil.
func NewSurface[T any](conn *wayland.Conn, surf *wayland.Surface, cfg Config, model *T, view func(*gui.Frame, *T)) *Surface[T] {
	s := newSurface[T](conn, conn.Seat(), surf, cfg)
	s.newRenderer = func(rc gui.RendererConfig) (renderer, func(*gui.Output) (bool, error), error) {
		r, err := gui.NewRenderer(rc)
		if err != nil {
			return nil, nil, err
		}
		return r, func(out *gui.Output) (bool, error) { return r.Render(out, model, view) }, nil
	}
	return s
}

// newSurface builds a Surface around the seams; the caller sets newRenderer.
func newSurface[T any](conn fdWatcher, cursor cursorSetter, surf wlSurface, cfg Config) *Surface[T] {
	s := &Surface[T]{conn: conn, cursor: cursor, surf: surf, cfg: cfg, want: wayland.CursorDefault, sent: wayland.CursorDefault,
		region: make([]wayland.Rect, 0, 4), live: make(map[uint64]int), timer: time.NewTimer(time.Hour)}
	s.timer.Stop()
	s.zoom = cfg.Zoom
	if s.zoom <= 0 {
		s.zoom = 1
	}
	return s
}

// ID returns the hosted surface's ID.
func (s *Surface[T]) ID() wayland.SurfaceID { return s.surf.ID() }

// Renderer returns the renderer, or nil until it is built.
func (s *Surface[T]) Renderer() *gui.Renderer {
	r, _ := s.r.(*gui.Renderer)
	return r
}

// Wake returns the renderer's wake channel, or nil until it is built. The
// channel changes when the renderer is rebuilt: read it again on every loop
// pass.
func (s *Surface[T]) Wake() <-chan struct{} {
	if s.r == nil {
		return nil
	}
	return s.r.Wake()
}

// Timer fires when Draw should run again. The channel never changes.
func (s *Surface[T]) Timer() <-chan time.Time { return s.timer.C }

// Invalidate requests a redraw.
func (s *Surface[T]) Invalidate() {
	if s.r != nil {
		s.r.Invalidate()
	}
}

// SetStyles replaces the style sheet with css, see gui.Renderer.SetStyles, and
// requests a redraw. Config.Renderer.Styles is not read any more: every renderer
// built later gets css.
func (s *Surface[T]) SetStyles(css string) error {
	s.styles = &css
	s.cfg.Renderer.Styles = ""
	if s.r == nil {
		return nil
	}
	return s.r.SetStyles(css)
}

// SetTextLook changes the look of text outside cell grids, see
// gui.Renderer.SetTextLook, also for every renderer built later, and requests a
// redraw.
func (s *Surface[T]) SetTextLook(look gui.TextLook) {
	s.cfg.Renderer.Text = look
	if s.r != nil {
		s.r.SetTextLook(look)
	}
}

// SetMotion changes how things are animated, see gui.Renderer.SetMotion, also for
// every renderer built later. Each call requests a frame.
func (s *Surface[T]) SetMotion(m gui.Motion) {
	s.cfg.Renderer.Motion = m
	if s.r != nil {
		s.r.SetMotion(m)
	}
}

// Zoom returns the current zoom.
func (s *Surface[T]) Zoom() float64 { return s.zoom }

// SetZoom scales the view by z; z <= 0 means 1. To keep drags and waiting input
// under the pointer, first call Renderer().RescalePointer(s.Zoom() / z), once
// the Renderer exists.
func (s *Surface[T]) SetZoom(z float64) {
	if z <= 0 {
		z = 1
	}
	s.zoom = z
	s.resize()
	s.Invalidate()
}

// Configure handles a configure of the surface. The first one opens the
// frame gate.
func (s *Surface[T]) Configure(w, h int32) {
	if !s.configured {
		s.configured, s.canPresent = true, true
	}
	if s.setup() {
		return
	}
	s.resize()
	s.Invalidate()
}

// Scale handles a changed preferred scale.
func (s *Surface[T]) Scale() {
	s.resize()
	s.Invalidate()
}

// FeedbackDone handles a complete dmabuf feedback round: it builds or
// rebuilds the renderer when needed.
func (s *Surface[T]) FeedbackDone() { s.setup() }

// Frame handles the frame callback: the next frame may be presented.
func (s *Surface[T]) Frame() { s.canPresent = true }

// FDReady handles a ready release eventfd. Ids of other surfaces are ignored.
func (s *Surface[T]) FDReady(id uint64) {
	if id>>32 != uint64(s.surf.ID()) || s.r == nil {
		return
	}
	if err := s.r.Released(id & 0xffffffff); err != nil {
		s.fail(fmt.Errorf("host: release buffer %d: %w", id&0xffffffff, err))
	}
}

// Pointer handles a pointer event: OnPointer sees it first, then it reaches
// the renderer in the zoomed logical space of the view. Every enter sets the
// cursor again, since the shape is only valid after an enter.
func (s *Surface[T]) Pointer(ev *wayland.PointerEvent) {
	switch ev.Kind {
	case wayland.PointerEnter:
		s.inside = true
		s.setCursor(s.want)
	case wayland.PointerLeave:
		s.inside = false
	}
	if s.cfg.OnPointer != nil && s.cfg.OnPointer(ev) || s.r == nil {
		return
	}
	in, ok := PointerInput(ev, s.zoom, s.mods)
	if !ok {
		return
	}
	s.in = in
	s.input()
}

// Key handles a key event: OnKey sees it first, then it reaches the
// renderer.
func (s *Surface[T]) Key(ev *wayland.KeyEvent) {
	if s.cfg.OnKey != nil && s.cfg.OnKey(ev) || s.r == nil {
		return
	}
	s.in = KeyInput(ev)
	s.input()
	s.in.Text = nil // valid only during the call
}

// KeyboardFocus sends a focus in or out to the renderer.
func (s *Surface[T]) KeyboardFocus(focused bool) {
	if s.r == nil {
		return
	}
	s.in = gui.Input{Kind: gui.InputFocusOut}
	if focused {
		s.in.Kind = gui.InputFocusIn
	}
	s.input()
}

// ModifiersChanged records the held modifiers; pointer presses carry them.
func (s *Surface[T]) ModifiersChanged(m wayland.Modifiers) { s.mods = Modifiers(m) }

// input hands s.in to OnInput, then to the renderer.
func (s *Surface[T]) input() {
	if s.cfg.OnInput != nil && s.cfg.OnInput(&s.in) {
		s.r.Invalidate()
	}
	s.r.Input(&s.in)
}

func (s *Surface[T]) setCursor(c wayland.CursorShape) {
	s.sent = c
	if err := s.cursor.SetCursor(c); err != nil {
		s.fail(fmt.Errorf("host: cursor: %w", err))
	}
}

// inputRegion forwards the view's input region when it changed. A failed
// send is fatal: the surface would keep a wrong region. A nil region is the whole surface; an empty one lets
// every event through.
func (s *Surface[T]) inputRegion() {
	if !s.cfg.InputRegion || !s.out.InputRectsChanged {
		return
	}
	var region []wayland.Rect
	if s.out.InputRects != nil {
		s.region = s.region[:0]
		for _, r := range s.out.InputRects {
			s.region = append(s.region, wayland.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height})
		}
		region = s.region
	}
	if err := s.surf.SetInputRegion(region); err != nil {
		s.fail(fmt.Errorf("host: input region: %w", err))
	}
}

// Err returns the first stored error, or nil. An error is fatal for the
// Surface and Draw returns the same one. An app that gates Draw, for example
// until [Surface.Renderer] is non-nil, must check Err on each loop pass:
// a renderer setup failure leaves Renderer nil forever.
func (s *Surface[T]) Err() error { return s.err }

// Draw returns the first stored error, then renders and presents a frame
// when one changed and the frame gate is open, and arms [Surface.Timer].
// An error is fatal for the Surface: every later Draw returns it.
func (s *Surface[T]) Draw() error {
	if s.err != nil {
		return s.err
	}
	if s.r == nil {
		return nil
	}
	if s.canPresent {
		ok, err := s.render(&s.out)
		if err != nil {
			s.fail(fmt.Errorf("host: render: %w", err))
			return s.err
		}
		s.stalled = !ok
		if ok {
			// The region goes first so that the first Present carries it; later
			// changes commit at once (see wayland).
			if s.inputRegion(); s.err != nil {
				return s.err
			}
			if err := s.present(); err != nil {
				s.fail(err)
				return s.err
			}
			if s.want = Cursor(s.out.Cursor); s.inside && s.want != s.sent {
				s.setCursor(s.want)
			}
		}
	}
	s.arm()
	return nil
}

// Close frees the renderer, its imports and the surface.
func (s *Surface[T]) Close() error {
	s.timer.Stop()
	return errors.Join(s.dropRenderer(), s.surf.Close())
}

// CloseAfterConn frees the renderer once the connection is closed: the
// connection already dropped the descriptor watches and Wayland objects.
func (s *Surface[T]) CloseAfterConn() error {
	s.timer.Stop()
	if s.r == nil {
		return nil
	}
	err := s.r.Close()
	s.r, s.render, s.fb = nil, nil, nil
	clear(s.live)
	return err
}

func (s *Surface[T]) fail(err error) {
	if s.err == nil {
		s.err = err
	}
}

// setup builds the renderer when the surface is configured and has
// feedback, and rebuilds it when the feedback changed. It reports whether it
// built one.
func (s *Surface[T]) setup() bool {
	fb := s.surf.Feedback()
	if !s.configured || fb == nil || s.r != nil && fb.Equal(s.fb) {
		return false
	}
	if err := s.dropRenderer(); err != nil {
		s.fail(fmt.Errorf("host: drop renderer: %w", err))
	}
	r, render, err := s.newRenderer(RendererConfig(fb, s.cfg.Renderer))
	if err != nil {
		s.fail(fmt.Errorf("host: renderer: %w", err))
		return false
	}
	s.r, s.render, s.fb = r, render, fb.Clone() // Feedback storage is reused
	if s.styles != nil {
		if err := s.r.SetStyles(*s.styles); err != nil {
			s.fail(fmt.Errorf("host: styles: %w", err))
		}
	}
	s.resize()
	s.r.Invalidate()
	return true
}

// dropRenderer stops watching the release fds, destroys the imports, then
// closes the renderer.
func (s *Surface[T]) dropRenderer() error {
	if s.r == nil {
		return nil
	}
	var errs []error
	for buffer, fd := range s.live {
		if err := s.conn.UnwatchFD(fd); err != nil {
			errs = append(errs, fmt.Errorf("unwatch buffer %d: %w", buffer, err))
		}
	}
	clear(s.live)
	errs = append(errs, s.surf.DestroyImports(), s.r.Close())
	s.r, s.render, s.fb, s.haveAcquire = nil, nil, nil, false
	return errors.Join(errs...)
}

// resize hands the zoomed logical size to the renderer.
func (s *Surface[T]) resize() {
	if s.r == nil {
		return
	}
	w, h, scale := s.surf.Size()
	s.r.Resize(int(float64(w)/s.zoom), int(float64(h)/s.zoom), scale*s.zoom)
}

// arm sets the timer for a frame waiting on the GPU or the next animation
// deadline, and stops it otherwise. After a stalled Render (no free buffer)
// a deadline already due would fire at once and spin Draw; only a future
// deadline is armed then, and the release fd (FDReady) wakes the loop.
func (s *Surface[T]) arm() {
	s.timer.Stop()
	if s.r.Pending() {
		s.timer.Reset(pendingRetry)
		return
	}
	at, ok := s.r.Deadline()
	if !ok || !s.canPresent {
		return
	}
	d := time.Until(at)
	if s.stalled && d <= 0 {
		return
	}
	s.timer.Reset(d)
}

// watchID packs the surface and a buffer into a Conn.WatchFD id.
func (s *Surface[T]) watchID(buffer uint64) uint64 { return uint64(s.surf.ID())<<32 | buffer }

// present hands the rendered frame to the surface: retired buffers are
// unwatched and destroyed, a new buffer is imported and watched, new
// timelines are imported, then the frame is committed.
func (s *Surface[T]) present() error {
	out := &s.out
	for _, rt := range out.Retired {
		if err := s.conn.UnwatchFD(rt.ReleaseFD); err != nil {
			return fmt.Errorf("host: unwatch retired buffer %d: %w", rt.Buffer, err)
		}
		delete(s.live, rt.Buffer)
		if err := s.surf.DestroyBuffer(rt.Buffer); err != nil {
			return fmt.Errorf("host: destroy retired buffer %d: %w", rt.Buffer, err)
		}
		// A buffer's release timeline is imported under the buffer's id.
		if err := s.surf.DestroyTimeline(rt.Buffer); err != nil {
			return fmt.Errorf("host: destroy retired timeline %d: %w", rt.Buffer, err)
		}
	}
	if out.NewBuffer {
		if out.Buffer >= 1<<32 {
			return fmt.Errorf("host: buffer id %d does not fit the 32-bit watch id", out.Buffer)
		}
		s.buf = wayland.Buffer{
			Width: out.Width, Height: out.Height, FourCC: out.FourCC, Modifier: out.Modifier,
			PlaneCount: out.PlaneCount,
		}
		for i, p := range out.Planes {
			s.buf.Planes[i] = wayland.Plane{FD: p.FD, Offset: p.Offset, Stride: p.Stride}
		}
		if err := s.surf.ImportBuffer(out.Buffer, &s.buf); err != nil {
			return fmt.Errorf("host: import buffer: %w", err)
		}
		if err := s.conn.WatchFD(out.ReleaseFD, s.watchID(out.Buffer)); err != nil {
			return fmt.Errorf("host: watch release fd: %w", err)
		}
		s.live[out.Buffer] = out.ReleaseFD
	}
	if out.NewTimelines {
		if !s.haveAcquire { // one acquire timeline per renderer
			if err := s.surf.ImportTimeline(out.Acquire.ID, out.Acquire.FD); err != nil {
				return fmt.Errorf("host: import acquire timeline: %w", err)
			}
			s.haveAcquire = true
		}
		if err := s.surf.ImportTimeline(out.Release.ID, out.Release.FD); err != nil {
			return fmt.Errorf("host: import release timeline: %w", err)
		}
	}
	s.damage = s.damage[:0]
	for _, r := range out.Damage {
		s.damage = append(s.damage, wayland.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height})
	}
	s.pres = wayland.Present{
		Buffer:          out.Buffer,
		AcquireTimeline: out.Acquire.ID,
		ReleaseTimeline: out.Release.ID,
		AcquirePoint:    out.AcquirePoint,
		ReleasePoint:    out.ReleasePoint,
		Damage:          s.damage,
		Opaque:          !s.cfg.Renderer.Transparent,
	}
	if err := s.surf.Present(&s.pres); err != nil {
		return fmt.Errorf("host: present: %w", err)
	}
	s.canPresent = false
	return nil
}

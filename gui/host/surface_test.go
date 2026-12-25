package host

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/gui"
	"bnema.dev/libnefer/wayland"
)

const testID wayland.SurfaceID = 3

// harness wires a Surface to generated mocks. Renderers are built from rs in
// order; each render hands out the next queued frame.
type harness struct {
	t       *testing.T
	conn    *mockfdWatcher
	cur     *mockcursorSetter
	surf    *mockwlSurface
	s       *Surface[int]
	fb      *wayland.Feedback
	rs      []*mockrenderer
	cfgs    []gui.RendererConfig
	frames  []gui.Output
	renders int
}

func newHarness(t *testing.T, cfg Config, renderers int) *harness {
	h := &harness{t: t, conn: newMockfdWatcher(t), cur: newMockcursorSetter(t), surf: newMockwlSurface(t)}
	h.surf.EXPECT().ID().Return(testID).Maybe()
	h.surf.EXPECT().Size().Return(800, 600, 1.5).Maybe()
	h.surf.EXPECT().Feedback().RunAndReturn(func() *wayland.Feedback { return h.fb }).Maybe()
	for range renderers {
		r := newMockrenderer(t)
		r.EXPECT().Resize(mock.Anything, mock.Anything, mock.Anything).Maybe()
		r.EXPECT().Invalidate().Maybe()
		r.EXPECT().Pending().Return(false).Maybe()
		r.EXPECT().Deadline().Return(time.Time{}, false).Maybe()
		h.rs = append(h.rs, r)
	}
	h.s = newSurface[int](h.conn, h.cur, h.surf, cfg)
	h.s.newRenderer = func(rc gui.RendererConfig) (renderer, func(*gui.Output) (bool, error), error) {
		require.Less(t, len(h.cfgs), len(h.rs), "unexpected renderer build")
		h.cfgs = append(h.cfgs, rc)
		return h.rs[len(h.cfgs)-1], h.render, nil
	}
	return h
}

func (h *harness) render(out *gui.Output) (bool, error) {
	h.renders++
	if len(h.frames) == 0 {
		return false, nil
	}
	*out, h.frames = h.frames[0], h.frames[1:]
	return true, nil
}

func feedback(dev uint64) *wayland.Feedback {
	return &wayland.Feedback{MainDevice: dev, Formats: []wayland.Format{{FourCC: 0x34325258}, {FourCC: 0x34325241, Modifier: 1}}}
}

// built returns a harness with its first renderer built.
func built(t *testing.T, cfg Config, renderers int) *harness {
	h := newHarness(t, cfg, renderers)
	h.fb = feedback(1)
	h.s.Configure(800, 600)
	require.Len(t, h.cfgs, 1)
	return h
}

func newBufferFrame(buffer uint64, fd int) gui.Output {
	return gui.Output{
		Buffer: buffer, NewBuffer: true, Width: 1200, Height: 900, FourCC: 0x34325258, PlaneCount: 1,
		Planes: [4]gui.Plane{{FD: 40, Stride: 4800}}, ReleaseFD: fd,
	}
}

func (h *harness) expectPresent() {
	h.surf.EXPECT().Present(mock.Anything).Return(nil)
}

func TestSurfaceNoBuildBeforeConfigureAndFeedback(t *testing.T) {
	h := newHarness(t, Config{}, 1)
	h.fb = feedback(1)
	h.s.FeedbackDone() // feedback but not configured
	assert.Empty(t, h.cfgs)
	assert.Nil(t, h.s.Wake())
	require.NoError(t, h.s.Draw())

	h2 := newHarness(t, Config{}, 1)
	h2.s.Configure(800, 600) // configured but no feedback
	assert.Empty(t, h2.cfgs)
	h2.fb = feedback(1)
	h2.s.FeedbackDone()
	assert.Len(t, h2.cfgs, 1)
}

func TestSurfaceBuildResizesZoomed(t *testing.T) {
	h := newHarness(t, Config{Zoom: 2, Renderer: gui.RendererConfig{Styles: "a.css", Transparent: true}}, 1)
	r := h.rs[0]
	r.ExpectedCalls = nil
	r.EXPECT().Resize(400, 300, 3.0).Once()
	r.EXPECT().Invalidate().Once()
	h.fb = feedback(7)
	h.s.Configure(800, 600)
	require.Len(t, h.cfgs, 1)
	assert.Equal(t, gui.RendererConfig{MainDevice: 7, Styles: "a.css", Transparent: true,
		Formats: []gui.Format{{FourCC: 0x34325258}, {FourCC: 0x34325241, Modifier: 1}}}, h.cfgs[0])
}

func TestSurfaceEqualFeedbackDoesNotRebuild(t *testing.T) {
	h := built(t, Config{}, 1)
	h.fb = feedback(1) // a new round with the same content
	h.s.FeedbackDone()
	h.s.FeedbackDone()
	assert.Len(t, h.cfgs, 1)
}

func TestSurfaceChangedFeedbackRebuilds(t *testing.T) {
	h := built(t, Config{}, 2)
	h.frames = []gui.Output{newBufferFrame(1, 50)}
	h.surf.EXPECT().ImportBuffer(uint64(1), mock.Anything).Return(nil)
	h.conn.EXPECT().WatchFD(50, uint64(testID)<<32|1).Return(nil)
	h.expectPresent()
	require.NoError(t, h.s.Draw())

	mock.InOrder(
		h.conn.EXPECT().UnwatchFD(50).Return(nil).Call,
		h.surf.EXPECT().DestroyImports().Return(nil).Call,
		h.rs[0].EXPECT().Close().Return(nil).Call,
	)
	h.fb = feedback(2)
	h.s.FeedbackDone()
	require.Len(t, h.cfgs, 2)
	assert.Equal(t, uint64(2), h.cfgs[1].MainDevice)
	assert.Same(t, h.rs[1], h.s.r)
	require.NoError(t, h.s.Draw())
}

func TestSurfaceSecondConfigureKeepsGateClosed(t *testing.T) {
	h := built(t, Config{}, 1)
	h.frames = []gui.Output{{Buffer: 1}, {Buffer: 1}}
	h.expectPresent()
	require.NoError(t, h.s.Draw())
	assert.Equal(t, 1, h.renders)

	h.s.Configure(800, 600)
	require.NoError(t, h.s.Draw())
	assert.Equal(t, 1, h.renders, "no render before Frame")

	h.s.Frame()
	require.NoError(t, h.s.Draw())
	assert.Equal(t, 2, h.renders)
}

func TestSurfaceRetiredBuffer(t *testing.T) {
	h := built(t, Config{}, 1)
	h.frames = []gui.Output{{Buffer: 2, Retired: []gui.Retired{{Buffer: 1, ReleaseFD: 50}}}}
	mock.InOrder(
		h.conn.EXPECT().UnwatchFD(50).Return(nil).Call,
		h.surf.EXPECT().DestroyBuffer(uint64(1)).Return(nil).Call,
		h.surf.EXPECT().DestroyTimeline(uint64(1)).Return(nil).Call,
		h.surf.EXPECT().Present(mock.Anything).Return(nil).Call,
	)
	require.NoError(t, h.s.Draw())
}

func TestSurfaceNewBufferImportsThenWatches(t *testing.T) {
	h := built(t, Config{}, 1)
	h.frames = []gui.Output{newBufferFrame(1, 50)}
	mock.InOrder(
		h.surf.EXPECT().ImportBuffer(uint64(1), &wayland.Buffer{
			Width: 1200, Height: 900, FourCC: 0x34325258, PlaneCount: 1,
			Planes: [4]wayland.Plane{{FD: 40, Stride: 4800}},
		}).Return(nil).Call,
		h.conn.EXPECT().WatchFD(50, uint64(testID)<<32|1).Return(nil).Call,
		h.surf.EXPECT().Present(mock.Anything).Return(nil).Call,
	)
	require.NoError(t, h.s.Draw())
}

func TestSurfaceBufferIDTooLarge(t *testing.T) {
	h := built(t, Config{}, 1)
	h.frames = []gui.Output{newBufferFrame(1<<32, 50)}
	assert.ErrorContains(t, h.s.Draw(), "32-bit")
}

func TestSurfaceAcquireTimelineImportedOnce(t *testing.T) {
	h := built(t, Config{}, 1)
	acq := gui.Timeline{ID: 100, FD: 60}
	h.frames = []gui.Output{
		{Buffer: 1, NewTimelines: true, Acquire: acq, Release: gui.Timeline{ID: 1, FD: 61}},
		{Buffer: 2, NewTimelines: true, Acquire: acq, Release: gui.Timeline{ID: 2, FD: 62}},
	}
	h.surf.EXPECT().ImportTimeline(uint64(100), 60).Return(nil).Once()
	h.surf.EXPECT().ImportTimeline(uint64(1), 61).Return(nil).Once()
	h.surf.EXPECT().ImportTimeline(uint64(2), 62).Return(nil).Once()
	h.expectPresent()
	require.NoError(t, h.s.Draw())
	h.s.Frame()
	require.NoError(t, h.s.Draw())
}

func TestSurfaceFDReady(t *testing.T) {
	h := built(t, Config{}, 1)
	h.s.FDReady(uint64(testID+1)<<32 | 1) // another surface: no Released call
	h.s.FDReady(1)                        // a raw id: no Released call
	h.rs[0].EXPECT().Released(uint64(1)).Return(nil).Once()
	h.s.FDReady(uint64(testID)<<32 | 1)
	require.NoError(t, h.s.Draw())
}

func TestSurfaceReleasedErrorReturnedByDraw(t *testing.T) {
	h := built(t, Config{}, 1)
	boom := errors.New("boom")
	h.rs[0].EXPECT().Released(uint64(1)).Return(boom).Once()
	h.rs[0].EXPECT().Released(uint64(2)).Return(errors.New("second")).Once()
	h.s.FDReady(uint64(testID)<<32 | 1)
	h.s.FDReady(uint64(testID)<<32 | 2)
	err := h.s.Draw()
	require.ErrorIs(t, err, boom, "the first error wins")
	assert.Zero(t, h.renders)
	assert.ErrorIs(t, h.s.Draw(), boom)
}

func TestSurfaceErrWithoutDraw(t *testing.T) {
	h := newHarness(t, Config{}, 0)
	boom := errors.New("boom")
	h.s.newRenderer = func(gui.RendererConfig) (renderer, func(*gui.Output) (bool, error), error) {
		return nil, nil, boom
	}
	require.NoError(t, h.s.Err())
	h.fb = feedback(1)
	h.s.Configure(800, 600)
	err := h.s.Err()
	require.ErrorIs(t, err, boom)
	assert.ErrorContains(t, err, "host: renderer:")
	assert.Nil(t, h.s.Renderer())
	assert.Equal(t, err, h.s.Draw())
}

func TestSurfaceOpaqueFollowsTransparent(t *testing.T) {
	for _, transparent := range []bool{false, true} {
		h := built(t, Config{Renderer: gui.RendererConfig{Transparent: transparent}}, 1)
		h.frames = []gui.Output{{Buffer: 1, Damage: []gui.Rect{{X: 1, Y: 2, Width: 3, Height: 4}}}}
		h.surf.EXPECT().Present(mock.Anything).RunAndReturn(func(p *wayland.Present) error {
			assert.Equal(t, !transparent, p.Opaque)
			assert.Equal(t, []wayland.Rect{{X: 1, Y: 2, Width: 3, Height: 4}}, p.Damage)
			return nil
		}).Once()
		require.NoError(t, h.s.Draw())
	}
}

func fired(c <-chan time.Time, within time.Duration) bool {
	select {
	case <-c:
		return true
	case <-time.After(within):
		return false
	}
}

func TestSurfaceTimer(t *testing.T) {
	t.Run("pending", func(t *testing.T) {
		h := built(t, Config{}, 1)
		h.rs[0].ExpectedCalls = nil
		h.rs[0].EXPECT().Pending().Return(true)
		require.NoError(t, h.s.Draw())
		assert.True(t, fired(h.s.Timer(), time.Second))
	})
	t.Run("deadline", func(t *testing.T) {
		h := built(t, Config{}, 1)
		h.rs[0].ExpectedCalls = nil
		h.rs[0].EXPECT().Pending().Return(false)
		h.rs[0].EXPECT().Deadline().Return(time.Now().Add(5*time.Millisecond), true)
		require.NoError(t, h.s.Draw())
		assert.True(t, fired(h.s.Timer(), time.Second))
	})
	t.Run("stopped", func(t *testing.T) {
		h := built(t, Config{}, 1)
		h.rs[0].ExpectedCalls = nil
		h.rs[0].EXPECT().Pending().Return(true).Once()
		require.NoError(t, h.s.Draw()) // armed for 2 ms
		h.rs[0].EXPECT().Pending().Return(false)
		h.rs[0].EXPECT().Deadline().Return(time.Time{}, false)
		require.NoError(t, h.s.Draw()) // nothing to wait for: stopped
		assert.False(t, fired(h.s.Timer(), 30*time.Millisecond))
	})
}

func TestSurfaceStalledRenderDoesNotSpin(t *testing.T) {
	h := built(t, Config{}, 1)
	r := h.rs[0]
	r.ExpectedCalls = nil
	r.EXPECT().Pending().Return(false)
	r.EXPECT().Deadline().Return(time.Now().Add(-time.Millisecond), true) // due: a frame-paced animation
	require.NoError(t, h.s.Draw())                                        // no free buffer: nothing built
	assert.Equal(t, 1, h.renders)
	assert.False(t, fired(h.s.Timer(), 30*time.Millisecond), "a due deadline after a stall must not fire")

	r.EXPECT().Released(uint64(1)).Return(nil).Once()
	h.s.FDReady(uint64(testID)<<32 | 1) // the buffer came back
	h.frames = []gui.Output{{Buffer: 1}}
	h.expectPresent()
	require.NoError(t, h.s.Draw())
	assert.Equal(t, 2, h.renders)
}

func TestSurfaceDrawErrorIsFatal(t *testing.T) {
	h := built(t, Config{}, 1)
	boom := errors.New("boom")
	h.s.render = func(*gui.Output) (bool, error) { return false, boom }
	require.ErrorIs(t, h.s.Draw(), boom)
	h.s.render = h.render
	require.ErrorIs(t, h.s.Draw(), boom)
	assert.Zero(t, h.renders)

	h2 := built(t, Config{}, 1)
	h2.frames = []gui.Output{{Buffer: 1}, {Buffer: 1}}
	h2.surf.EXPECT().Present(mock.Anything).Return(boom).Once()
	require.ErrorIs(t, h2.s.Draw(), boom)
	h2.s.Frame()
	require.ErrorIs(t, h2.s.Draw(), boom)
	assert.Equal(t, 1, h2.renders)
}

func TestSurfaceClose(t *testing.T) {
	h := built(t, Config{}, 1)
	h.surf.EXPECT().DestroyImports().Return(nil).Once()
	h.rs[0].EXPECT().Close().Return(nil).Once()
	h.surf.EXPECT().Close().Return(nil).Once()
	require.NoError(t, h.s.Close())
	assert.Nil(t, h.s.Wake())
}

func TestSurfaceCloseAfterConn(t *testing.T) {
	h := built(t, Config{}, 1)
	h.rs[0].EXPECT().Close().Return(nil).Once()
	require.NoError(t, h.s.CloseAfterConn())
	require.NoError(t, h.s.CloseAfterConn())
}

func TestSurfaceConsumedKeyDoesNotReachInput(t *testing.T) {
	var seen *wayland.KeyEvent
	h := built(t, Config{OnKey: func(ev *wayland.KeyEvent) bool { seen = ev; return ev.Keysym == 0x61 }}, 1)
	a := wayland.KeyEvent{Keysym: 0x61, Pressed: true}
	h.s.Key(&a) // consumed: no Input call (the mock would fail)
	assert.Same(t, &a, seen)

	h.rs[0].EXPECT().Input(mock.MatchedBy(func(in *gui.Input) bool {
		return in.Kind == gui.InputKey && in.Keysym == 0x62
	})).Return(true).Once()
	b := wayland.KeyEvent{Keysym: 0x62, Pressed: true}
	h.s.Key(&b)
}

func TestSurfaceConsumedPointerDoesNotReachInput(t *testing.T) {
	h := built(t, Config{OnPointer: func(*wayland.PointerEvent) bool { return true }}, 1)
	h.s.Pointer(&wayland.PointerEvent{Kind: wayland.PointerMotion})
}

func TestSurfaceOnInput(t *testing.T) {
	var got []gui.Input
	h := built(t, Config{Zoom: 2, OnInput: func(in *gui.Input) bool {
		got = append(got, *in)
		return in.Kind == gui.InputPointerMotion
	}}, 1)
	r := h.rs[0]
	r.ExpectedCalls = nil
	mock.InOrder(
		r.EXPECT().Invalidate().Call.Once(), // OnInput returned true
		r.EXPECT().Input(mock.MatchedBy(func(in *gui.Input) bool {
			return in.Kind == gui.InputPointerMotion && in.X == 5
		})).Return(true).Call.Once(),
		r.EXPECT().Input(mock.MatchedBy(func(in *gui.Input) bool {
			return in.Kind == gui.InputPointerLeave
		})).Return(false).Call.Once(),
	)
	h.s.Pointer(&wayland.PointerEvent{Kind: wayland.PointerMotion, X: 10})
	h.cur.EXPECT().SetCursor(mock.Anything).Return(nil).Maybe()
	h.s.Pointer(&wayland.PointerEvent{Kind: wayland.PointerLeave})
	require.Len(t, got, 2)
	assert.Equal(t, gui.Input{Kind: gui.InputPointerMotion, X: 5}, got[0])
}

func TestSurfacePressCarriesModifiers(t *testing.T) {
	h := built(t, Config{}, 1)
	h.s.ModifiersChanged(wayland.ModShift | wayland.ModCapsLock)
	h.rs[0].EXPECT().Input(mock.MatchedBy(func(in *gui.Input) bool {
		return in.Kind == gui.InputPointerPress && in.Modifiers == gui.ModShift|gui.ModCapsLock
	})).Return(true).Once()
	h.s.Pointer(&wayland.PointerEvent{Kind: wayland.PointerButton, Button: 272, Pressed: true})
}

func TestSurfaceKeyboardFocus(t *testing.T) {
	h := built(t, Config{}, 1)
	mock.InOrder(
		h.rs[0].EXPECT().Input(&gui.Input{Kind: gui.InputFocusIn}).Return(true).Call.Once(),
		h.rs[0].EXPECT().Input(&gui.Input{Kind: gui.InputFocusOut}).Return(true).Call.Once(),
	)
	h.s.KeyboardFocus(true)
	h.s.KeyboardFocus(false)
}

func TestSurfaceEventsDroppedWithoutRenderer(t *testing.T) {
	h := newHarness(t, Config{}, 0)
	h.s.Key(&wayland.KeyEvent{Keysym: 0x61})
	h.s.KeyboardFocus(true)
	h.s.Pointer(&wayland.PointerEvent{Kind: wayland.PointerMotion})
}

func TestSurfaceCursor(t *testing.T) {
	h := built(t, Config{}, 1)
	h.rs[0].EXPECT().Input(mock.Anything).Return(true).Maybe()
	h.expectPresent()
	draw := func(c gui.Cursor) {
		t.Helper()
		h.frames = []gui.Output{{Buffer: 1, Cursor: c}}
		h.s.Frame()
		require.NoError(t, h.s.Draw())
	}
	enter := &wayland.PointerEvent{Kind: wayland.PointerEnter}
	leave := &wayland.PointerEvent{Kind: wayland.PointerLeave}
	mock.InOrder(
		h.cur.EXPECT().SetCursor(wayland.CursorText).Return(nil).Call.Once(),    // enter: the shape already drawn
		h.cur.EXPECT().SetCursor(wayland.CursorPointer).Return(nil).Call.Once(), // changed while inside
		h.cur.EXPECT().SetCursor(wayland.CursorDefault).Return(nil).Call.Once(), // re-enter over blank
	)
	draw(gui.CursorText) // outside: not sent, but remembered
	h.s.Pointer(enter)
	draw(gui.CursorText) // unchanged: not sent
	draw(gui.CursorPointer)
	h.s.Pointer(leave)
	draw(gui.CursorDefault) // outside: not sent
	h.s.Pointer(enter)
	draw(gui.CursorDefault) // already sent on enter
}

func TestSurfaceInputRegion(t *testing.T) {
	h := built(t, Config{InputRegion: true}, 1)
	rects := []gui.Rect{{X: 1, Y: 2, Width: 3, Height: 4}}
	want := []wayland.Rect{{X: 1, Y: 2, Width: 3, Height: 4}}
	h.frames = []gui.Output{
		{Buffer: 1, InputRects: rects}, // unchanged: not sent
		{Buffer: 1, InputRects: rects, InputRectsChanged: true},
		{Buffer: 1, InputRects: []gui.Rect{}, InputRectsChanged: true},
		{Buffer: 1, InputRectsChanged: true},
	}
	present := h.surf.EXPECT().Present(mock.Anything).Return(nil).Call.Once()
	mock.InOrder(
		present,
		h.surf.EXPECT().SetInputRegion(want).Return(nil).Call.Once(),
		h.surf.EXPECT().Present(mock.Anything).Return(nil).Call.Once(), // the region is set before the commit
		h.surf.EXPECT().SetInputRegion([]wayland.Rect{}).Return(nil).Call.Once(),
		h.surf.EXPECT().Present(mock.Anything).Return(nil).Call.Once(),
		h.surf.EXPECT().SetInputRegion([]wayland.Rect(nil)).Return(nil).Call.Once(),
		h.surf.EXPECT().Present(mock.Anything).Return(nil).Call.Once(),
	)
	for range 4 {
		require.NoError(t, h.s.Draw())
		h.s.Frame()
	}
}

func TestSurfaceInputRegionErrorIsFatal(t *testing.T) {
	h := built(t, Config{InputRegion: true}, 1)
	boom := errors.New("boom")
	h.frames = []gui.Output{{Buffer: 1, InputRectsChanged: true}, {Buffer: 1, InputRectsChanged: true}}
	h.surf.EXPECT().SetInputRegion([]wayland.Rect(nil)).Return(boom).Once()
	require.ErrorIs(t, h.s.Draw(), boom) // no Present: the frame is not committed
	h.s.Frame()
	require.ErrorIs(t, h.s.Draw(), boom)
	assert.Equal(t, 1, h.renders)
}

func TestSurfaceInputRegionOff(t *testing.T) {
	h := built(t, Config{}, 1)
	h.expectPresent()
	h.frames = []gui.Output{{Buffer: 1, InputRectsChanged: true}}
	require.NoError(t, h.s.Draw()) // no SetInputRegion call
}

// TestAllocSurface checks that the steady-state paths of Surface allocate
// nothing outside the mocks they call.
func TestAllocSurface(t *testing.T) {
	skipUnderRace(t)
	h := built(t, Config{InputRegion: true, OnInput: func(*gui.Input) bool { return false }}, 1)
	r, surf := h.rs[0], h.surf
	r.EXPECT().Input(mock.Anything).Return(true)
	r.EXPECT().Released(mock.Anything).Return(nil)
	surf.EXPECT().Present(mock.Anything).Return(nil)
	frame := gui.Output{Buffer: 1, Damage: []gui.Rect{{Width: 4, Height: 4}}}
	presenting := func(out *gui.Output) (bool, error) { *out = frame; return true, nil }
	idle := func(*gui.Output) (bool, error) { return false, nil }
	pev := wayland.PointerEvent{Kind: wayland.PointerAxis, DY: 3, Source: wayland.AxisSourceFinger}
	press := wayland.PointerEvent{Kind: wayland.PointerButton, Pressed: true}
	kev := wayland.KeyEvent{Keysym: 0x61, Text: []byte("a"), Pressed: true}
	h.s.ModifiersChanged(wayland.ModShift)
	watch := uint64(testID)<<32 | 1

	cases := []struct {
		name string
		run  func()
	}{
		{"draw no change",
			func() { h.s.render = idle; _ = h.s.Draw() }},
		{"present without a new buffer",
			func() { h.s.render = presenting; h.s.Frame(); _ = h.s.Draw() }},
		{"pointer",
			func() { h.s.Pointer(&pev); h.s.Pointer(&press) }},
		{"key",
			func() { h.s.Key(&kev) }},
		{"fdready",
			func() { h.s.FDReady(watch) }},
	}
	for _, c := range cases {
		assertNoAllocs(t, c.name, "libnefer/gui/host.(*Surface[", c.run)
	}
	require.NoError(t, h.s.Draw())
}

func TestSurfaceStylesAndTextLookBeforeRenderer(t *testing.T) {
	h := newHarness(t, Config{Renderer: gui.RendererConfig{Styles: "a.css"}}, 2)
	look := gui.TextLook{Thickness: 1, Hint: true}
	require.NoError(t, h.s.SetStyles("app { color: red; }"))
	h.s.SetTextLook(look)
	for i, r := range h.rs {
		r.EXPECT().SetStyles("app { color: red; }").Return(nil).Once()
		if i == 0 {
			r.EXPECT().Close().Return(nil).Once()
		}
	}
	h.surf.EXPECT().DestroyImports().Return(nil).Once()
	h.fb = feedback(1)
	h.s.Configure(800, 600)
	h.fb = feedback(2)
	h.s.FeedbackDone()
	require.Len(t, h.cfgs, 2)
	for _, cfg := range h.cfgs {
		assert.Empty(t, cfg.Styles, "the file is not read again")
		assert.Equal(t, look, cfg.Text)
	}
}

func TestSurfaceStylesAndTextLookOfRunningRenderer(t *testing.T) {
	h := built(t, Config{}, 1)
	look := gui.TextLook{Thickness: 2}
	h.rs[0].EXPECT().SetStyles("").Return(nil).Once()
	h.rs[0].EXPECT().SetTextLook(look).Once()
	require.NoError(t, h.s.SetStyles(""))
	h.s.SetTextLook(look)
	failed := errors.New("closed")
	h.rs[0].EXPECT().SetStyles("x").Return(failed).Once()
	require.ErrorIs(t, h.s.SetStyles("x"), failed)
}

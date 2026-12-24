package capture_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	wlproto "bnema.dev/go-wayland-bindings/client/wayland"
	"bnema.dev/go-wayland-bindings/client/wlrlayershell"
	"bnema.dev/go-wayland-bindings/client/xdgshell"
	"bnema.dev/libnefer/wayland"
	"bnema.dev/libnefer/wayland/capture"
	"bnema.dev/libnefer/wayland/internal/testheadless"
	"bnema.dev/wlturbo/wl"
)

// These tests run against a NeferWL started headless in an isolated runtime
// directory (NEFERWL_BIN names its binary). Ephemeral headless
// sessions skip NeferWL's permission checks, so the test binary may list and
// capture toplevels; a refused capture is covered by the wire tests.

const (
	colorA = 0xff2060c0 // argb8888 of the selected toplevel
	colorB = 0xffc03020 // argb8888 of the overlay that covers it
)

// session is one headless compositor with a connection, a lister and a
// capturer, and the two painted surfaces.
type session struct {
	comp *testheadless.Session
	c    *wayland.Conn
	l    *capture.Lister
	cp   *capture.Capturer
	win  *window
	top  capture.Toplevel
}

func connect(t *testing.T, socket string) *wayland.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for {
		c, err := wayland.Connect(ctx, socket)
		if err == nil {
			t.Cleanup(func() { _ = c.Close() })
			return c
		}
		require.NoError(t, ctx.Err(), "connect: %v", err) // the socket exists before listen(): retry
	}
}

// window is a plain wl_surface with an xdg-toplevel or layer-shell role. It
// does not use wayland.Surface: that one is built for explicit-sync
// DMA-BUF presentation and NeferWL refuses a plain shm buffer on it ("buffer
// without acquire point"). The configure events arrive on the reader
// goroutine, so they are handed over through a channel.
type window struct {
	surf       *wlproto.Surface
	configured chan [2]int32
	destroy    func() error
	// width and height are the size of the latest awaited configure.
	width, height int32
}

func bind[P wl.Proxy](t *testing.T, c *wayland.Conn, iface string, v uint32, f func(*wl.Context) P) P {
	t.Helper()
	p, _, err := c.Bind(iface, v, f)
	require.NoError(t, err)
	return p
}

// newToplevel creates the xdg-toplevel and waits for its first configure.
func newToplevel(t *testing.T, c *wayland.Conn, title string) *window {
	t.Helper()
	comp := bind(t, c, wlproto.CompositorInterface, 4, wlproto.NewCompositor)
	wm := bind(t, c, xdgshell.XdgWmBaseInterface, 1, xdgshell.NewXdgWmBase)
	w := &window{configured: make(chan [2]int32, 8)}
	var err error
	w.surf, err = comp.CreateSurface()
	require.NoError(t, err)
	xs, err := wm.GetXdgSurface(w.surf)
	require.NoError(t, err)
	tl, err := xs.GetToplevel()
	require.NoError(t, err)
	var size [2]int32 // reader goroutine only
	tl.OnConfigure(func(width, height int32, _ []byte) { size = [2]int32{width, height} })
	xs.OnConfigure(func(serial uint32) {
		_ = xs.AckConfigure(serial)
		select {
		case w.configured <- size:
		default:
		}
	})
	require.NoError(t, tl.SetTitle(title))
	require.NoError(t, w.surf.Commit())
	w.destroy = func() error {
		err := tl.Destroy()
		if e := xs.Destroy(); err == nil {
			err = e
		}
		if e := w.surf.Destroy(); err == nil {
			err = e
		}
		return err
	}
	waitConfigure(t, w)
	return w
}

// newOverlay creates a layer-shell overlay anchored to all edges and waits
// for the size the compositor gives it.
func newOverlay(t *testing.T, c *wayland.Conn) (*window, int32, int32) {
	t.Helper()
	comp := bind(t, c, wlproto.CompositorInterface, 4, wlproto.NewCompositor)
	ls := bind(t, c, wlrlayershell.LayerShellInterface, 1, wlrlayershell.NewLayerShell)
	w := &window{configured: make(chan [2]int32, 8)}
	var err error
	w.surf, err = comp.CreateSurface()
	require.NoError(t, err)
	l, err := ls.GetLayerSurface(w.surf, nil, wlrlayershell.LAYER_OVERLAY, "capture-test")
	require.NoError(t, err)
	l.OnConfigure(func(serial, width, height uint32) {
		_ = l.AckConfigure(serial)
		select {
		case w.configured <- [2]int32{int32(width), int32(height)}:
		default:
		}
	})
	require.NoError(t, l.SetAnchor(wlrlayershell.ANCHOR_TOP|wlrlayershell.ANCHOR_BOTTOM|wlrlayershell.ANCHOR_LEFT|wlrlayershell.ANCHOR_RIGHT))
	require.NoError(t, l.SetSize(0, 0))
	require.NoError(t, w.surf.Commit())
	w.destroy = func() error {
		err := l.Destroy()
		if e := w.surf.Destroy(); err == nil {
			err = e
		}
		return err
	}
	waitSize(t, w)
	return w, w.width, w.height
}

// waitSize waits for a configure with a real size: the compositor may
// configure with 0x0 before it knows the output.
func waitSize(t *testing.T, w *window) {
	t.Helper()
	for w.width <= 0 || w.height <= 0 {
		sz := waitConfigure(t, w)
		w.width, w.height = sz[0], sz[1]
	}
}

// waitConfigure returns the next configure size.
func waitConfigure(t *testing.T, w *window) [2]int32 {
	t.Helper()
	select {
	case sz := <-w.configured:
		return sz
	case <-time.After(10 * time.Second):
		t.Fatal("no configure")
		return [2]int32{}
	}
}

// paint attaches a width x height shm buffer filled with argb to w and
// commits it.
func paint(t *testing.T, c *wayland.Conn, w *window, width, height int32, argb uint32) {
	t.Helper()
	shm := bind(t, c, wlproto.ShmInterface, 1, wlproto.NewShm)
	size := int(width * height * 4)
	fd, err := unix.MemfdCreate("capture-test", unix.MFD_CLOEXEC)
	require.NoError(t, err)
	require.NoError(t, unix.Ftruncate(fd, int64(size)))
	mem, err := unix.Mmap(fd, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	require.NoError(t, err)
	for i := 0; i < size; i += 4 {
		mem[i], mem[i+1], mem[i+2], mem[i+3] = byte(argb), byte(argb>>8), byte(argb>>16), byte(argb>>24)
	}
	_ = unix.Munmap(mem)
	pool, err := shm.CreatePool(fd, int32(size)) // closes fd once sent
	require.NoError(t, err)
	buf, err := pool.CreateBuffer(0, width, height, width*4, wlproto.FORMAT_ARGB8888)
	require.NoError(t, err)
	require.NoError(t, pool.Destroy())
	require.NoError(t, w.surf.Attach(buf, 0, 0))
	require.NoError(t, w.surf.DamageBuffer(0, 0, width, height))
	require.NoError(t, w.surf.Commit())
}

func (e *session) dispatchUntil(t *testing.T, done func() bool) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		require.NoError(t, e.c.Dispatch(nil))
		require.NoError(t, e.l.Dispatch())
		if done() {
			return
		}
		select {
		case <-e.c.Wake():
		case <-e.l.Changed():
		case <-timeout:
			t.Fatal("timed out waiting for events")
		}
	}
}

// start brings up the compositor, maps a toplevel painted colorA and a
// full-output layer-shell overlay painted colorB over it, and waits until the
// toplevel is listed.
func start(t *testing.T) *session {
	t.Helper()
	comp := testheadless.Start(t)
	c := connect(t, comp.Socket)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("neferwl log:\n%s", comp.Log())
		}
	})
	l, err := capture.NewLister(c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	e := &session{comp: comp, c: c, l: l}

	e.win = newToplevel(t, c, "capture-target")
	// NeferWL sizes a toplevel once it is mapped: map it, then paint it again
	// at the size it was given.
	paint(t, c, e.win, 16, 16, colorA)
	waitSize(t, e.win)
	paint(t, c, e.win, e.win.width, e.win.height, colorA)
	overlay, ow, oh := newOverlay(t, c)
	paint(t, c, overlay, ow, oh, colorB)

	e.dispatchUntil(t, func() bool { return len(l.Toplevels()) == 1 })
	e.top = l.Toplevels()[0]
	require.Equal(t, "capture-target", e.top.Title)

	e.cp, err = capture.NewCapturer(c, l, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = e.cp.Close() })
	return e
}

// requireColor checks that every pixel of f is want.
func requireColor(t *testing.T, f *capture.Frame, want uint32) {
	t.Helper()
	require.Len(t, f.Pix, f.Stride*f.Height)
	for y := range f.Height {
		for x := range f.Width {
			o := y*f.Stride + x*4
			px := uint32(f.Pix[o]) | uint32(f.Pix[o+1])<<8 | uint32(f.Pix[o+2])<<16 | uint32(f.Pix[o+3])<<24
			if f.Format == wlproto.FORMAT_XRGB8888 {
				px |= 0xff000000
			}
			if px != want {
				t.Fatalf("pixel (%d,%d) = %#08x, want only %#08x", x, y, px, want)
			}
		}
	}
}

// TestHeadlessCaptureWithoutOverlay captures the toplevel under the overlay:
// the frame has the toplevel's size and none of the overlay's colour, while the
// output shows the overlay.
func TestHeadlessCaptureWithoutOverlay(t *testing.T) {
	e := start(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	output, err := capture.NewOutputCapturer(e.c, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, output.Close()) }()
	// The virtual output can be announced after the connection was set up.
	e.dispatchUntil(t, func() bool { return len(e.c.Outputs()) == 1 })
	var shown capture.Frame
	require.NoError(t, output.Capture(ctx, e.c.Outputs()[0].Global, &shown))
	requireColor(t, &shown, colorB) // the overlay really covers the toplevel

	var f capture.Frame
	require.NoError(t, e.cp.Capture(ctx, e.top, &f))
	require.Equal(t, int(e.win.width), f.Width)
	require.Equal(t, int(e.win.height), f.Height)
	requireColor(t, &f, colorA)
}

func TestHeadlessCaptureWrongTarget(t *testing.T) {
	e := start(t)
	require.NoError(t, e.win.destroy())
	e.dispatchUntil(t, func() bool { return len(e.l.Toplevels()) == 0 })

	var f capture.Frame
	require.ErrorIs(t, e.cp.Capture(context.Background(), e.top, &f), capture.ErrGone)
	require.Empty(t, f.Pix)
}

// TestHeadlessCaptureCancel cancels the context while a capture may be in
// flight. NeferWL exposes no observable session table, so the "no leaked
// session" check is two-fold: the wire test in the root package proves the
// source, session and frame destroy requests are sent on cancellation, and
// here the compositor must stay healthy: no protocol error is logged and the
// same connection captures again.
func TestHeadlessCaptureCancel(t *testing.T) {
	e := start(t)
	var f capture.Frame
	for range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		go cancel() // races with the capture on purpose: either outcome is valid
		err := e.cp.Capture(ctx, e.top, &f)
		cancel()
		if err != nil {
			require.Condition(t, func() bool {
				return errors.Is(err, context.Canceled) || errors.Is(err, capture.ErrDenied)
			}, "unexpected error: %v", err)
		}
	}
	// The connection is still usable: a roundtrip and a new capture work.
	require.NoError(t, e.c.Roundtrip())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, e.cp.Capture(ctx, e.top, &f))
	log := e.comp.Log()
	require.NotContains(t, log, "protocol error")
	require.NotContains(t, log, "panic")
}

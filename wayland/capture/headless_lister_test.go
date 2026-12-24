package capture_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	wlproto "bnema.dev/go-wayland-bindings/client/wayland"
	"bnema.dev/libnefer/wayland"
	"bnema.dev/libnefer/wayland/capture"
	"bnema.dev/libnefer/wayland/internal/testheadless"
)

// TestHeadlessListerCycles opens and closes many listers on one connection,
// half of them while the compositor is still announcing the toplevel. The
// connection survives, and object ids are reused: nothing piles up.
func TestHeadlessListerCycles(t *testing.T) {
	const cycles = 100
	comp := testheadless.Start(t)
	c := connect(t, comp.Socket)
	win := newToplevel(t, c, "listed")
	paint(t, c, win, 16, 16, colorA)
	compositor := bind(t, c, wlproto.CompositorInterface, 4, wlproto.NewCompositor)

	// nextID creates and destroys an object, which shows how high ids are.
	nextID := func() uint32 {
		s, err := compositor.CreateSurface()
		require.NoError(t, err)
		id := s.ID()
		require.NoError(t, s.Destroy())
		require.NoError(t, c.Roundtrip())
		return id
	}
	cycle := func(wait bool) {
		l, err := capture.NewLister(c)
		require.NoError(t, err)
		if wait {
			e := &session{c: c, l: l}
			e.dispatchUntil(t, func() bool { return len(l.Toplevels()) == 1 })
		}
		require.NoError(t, l.Close())
		require.NoError(t, c.Roundtrip())   // the late toplevel and finished
		require.NoError(t, c.Dispatch(nil)) // destroys them
		require.NoError(t, c.Roundtrip())   // delete_id
		require.Empty(t, l.Toplevels())
	}
	cycle(true)
	before := nextID()

	for i := range cycles {
		cycle(i%2 == 0)
	}

	require.Less(t, nextID(), before+10, "ids grew with the cycles")
	var h wayland.NopHandler
	require.NoError(t, c.Dispatch(h))
	require.NotContains(t, comp.Log(), "protocol error")
}

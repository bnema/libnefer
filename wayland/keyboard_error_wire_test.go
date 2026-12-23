package wayland_test

import (
	"os"
	"path/filepath"
	"testing"

	xkb "bnema.dev/purego-xkbcommon"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"bnema.dev/libnefer/wayland"
	waylandmocks "bnema.dev/libnefer/wayland/mocks"
)

// versionedGlobals is seatGlobals with iface announced at version 0, which
// makes binding it fail.
func versionedGlobals(iface string) []wireGlobal {
	globals := append([]wireGlobal{}, seatGlobals...)
	for i := range globals {
		if globals[i].iface == iface {
			globals[i].version = 0
		}
	}
	return globals
}

// bindFailure creates a surface, which binds the seat; the next Dispatch
// reports the failure.
func bindFailure(t *testing.T, iface string) *wayland.Conn {
	t.Helper()
	c, _ := connectWire(t, versionedGlobals(iface), surfaceOutputs)
	_, err := c.NewToplevel("seat", 64, 48)
	require.NoError(t, err)
	return c
}

// sendKeymapFD sends a wl_keyboard.keymap with a descriptor that cannot be
// read.
func sendKeymapFD(t *testing.T, p *seatPeer) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(t.TempDir(), "keymap"), os.O_CREATE|os.O_WRONLY, 0o600)
	require.NoError(t, err)
	defer f.Close()
	_, err = f.WriteString("keymap")
	require.NoError(t, err)
	_, kb := p.ids()
	body := appendU32(appendU32(nil, 1), 6)
	_, _, err = p.srv.conn.WriteMsgUnix(frame(kb, 0, body), unix.UnixRights(int(f.Fd())), nil)
	require.NoError(t, err)
}

// breakFD makes fd refer to /dev/null, so that epoll and timerfd calls on it
// fail with EINVAL.
func breakFD(t *testing.T, fd int) {
	t.Helper()
	null, err := unix.Open(os.DevNull, unix.O_RDONLY|unix.O_CLOEXEC, 0)
	require.NoError(t, err)
	defer unix.Close(null)
	require.NoError(t, unix.Dup3(null, fd, unix.O_CLOEXEC))
}

// queuedKeyboard is a connection whose next Dispatch creates the keyboard.
func queuedKeyboard(t *testing.T) (*wayland.Conn, *wireServer) {
	t.Helper()
	c, srv := connectWire(t, seatGlobals, surfaceOutputs)
	peer := newSeatPeer(t, srv)
	_, err := c.NewToplevel("seat", 64, 48)
	require.NoError(t, err)
	require.NoError(t, c.Roundtrip())
	peer.capabilities(2)
	require.NoError(t, c.Roundtrip()) // queued, not dispatched
	return c, srv
}

// TestKeyboardErrors checks which seat errors match ErrKeyboard, and that
// their cause stays reachable.
func TestKeyboardErrors(t *testing.T) {
	// dispatchError runs one Dispatch after the other until it reports an error.
	dispatchError := func(t *testing.T, c *wayland.Conn) error {
		t.Helper()
		var got error
		h := waylandmocks.NewMockHandler(t)
		h.EXPECT().Error(mock.Anything).Run(func(err error) { got = err }).Return().Once()
		dispatchUntil(t, c, h, func() bool { return got != nil })
		return got
	}
	tests := []struct {
		name     string
		report   func(t *testing.T) error
		message  string
		keyboard bool
		cause    error // nil: the error has no underlying cause
	}{
		{"bind wl_seat", func(t *testing.T) error {
			return dispatchError(t, bindFailure(t, "wl_seat"))
		}, "wayland: bind wl_seat: ", true, wayland.ErrGlobalNotFound},
		{"keyboard", func(t *testing.T) error {
			// The library must be loaded while descriptors are still available.
			require.NoError(t, xkb.Available())
			c, _ := queuedKeyboard(t)

			// No new descriptor: the repeat timer cannot be created.
			var limit unix.Rlimit
			require.NoError(t, unix.Getrlimit(unix.RLIMIT_NOFILE, &limit))
			require.NoError(t, unix.Setrlimit(unix.RLIMIT_NOFILE, &unix.Rlimit{Max: limit.Max}))
			defer func() { require.NoError(t, unix.Setrlimit(unix.RLIMIT_NOFILE, &limit)) }()
			return dispatchError(t, c)
		}, "wayland: keyboard: ", true, unix.EMFILE},
		{"watch repeat timer", func(t *testing.T) error {
			c, _ := queuedKeyboard(t)
			breakFD(t, c.EpollFD())
			return dispatchError(t, c)
		}, "wayland: watch fd ", true, unix.EINVAL},
		{"get wl_keyboard", func(t *testing.T) error {
			c, srv := queuedKeyboard(t)
			srv.closeConn() // the request cannot be written
			var got error
			h := waylandmocks.NewMockHandler(t)
			h.EXPECT().Error(mock.Anything).Run(func(err error) { got = err }).Return().Once()
			_ = c.Dispatch(h) // may also report the lost connection
			return got
		}, "wayland: get wl_keyboard: ", true, unix.EPIPE},
		{"keymap descriptor unavailable", func(t *testing.T) error {
			c, _, _, _ := seatSetup(t)
			c.PostSeatBad()
			return dispatchError(t, c)
		}, "wayland: keymap descriptor unavailable", true, nil},
		{"unsupported keymap format", func(t *testing.T) error {
			c, _, peer, _ := seatSetup(t)
			_, kb := peer.ids()
			peer.keymap(kb, 7)
			return dispatchError(t, c)
		}, "wayland: unsupported keymap format 7 ", true, nil},
		{"keymap", func(t *testing.T) error {
			c, _, peer, _ := seatSetup(t)
			sendKeymapFD(t, peer)
			return dispatchError(t, c)
		}, "wayland: keymap: ", true, unix.EBADF},
		{"repeat timer", func(t *testing.T) error {
			c, _, peer, _ := seatSetup(t)
			_, kb := peer.ids()
			breakFD(t, c.Seat().RepeatTimerFD())
			// repeat_info with rate 0 disarms the timer.
			peer.srv.write(frame(kb, 5, appendU32(appendU32(nil, 0), 0)))
			return dispatchError(t, c)
		}, "wayland: repeat timer: ", false, unix.EINVAL},
		{"invalid cursor shape", func(t *testing.T) error {
			c, _, _, _ := seatSetup(t)
			return c.Seat().SetCursor(0)
		}, "wayland: invalid cursor shape 0", false, nil},
		{"clipboard unavailable", func(t *testing.T) error {
			c, _, _, _ := seatSetup(t) // no wl_data_device_manager
			return c.Seat().SetClipboardText([]byte("x"))
		}, "wayland: clipboard unavailable", false, wayland.ErrNoClipboard},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.report(t)
			require.ErrorContains(t, err, tt.message)
			if tt.keyboard {
				require.ErrorIs(t, err, wayland.ErrKeyboard)
			} else {
				require.NotErrorIs(t, err, wayland.ErrKeyboard)
			}
			if tt.cause != nil {
				require.ErrorIs(t, err, tt.cause)
			}
		})
	}
}

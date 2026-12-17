package control_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
	"bnema.dev/libnefer/control/unixsock"
	controlmocks "bnema.dev/libnefer/internal/mocks/control"
)

var helloReply = control.Reply{
	OK: true, V: 1, Caps: []string{"read", "act"},
	Commands: []control.Command{
		{Name: "focus-workspace", Kind: "action-arg"},
		{Name: "output-add", Kind: "admin"},
	},
}

// runtimeDir creates a runtime dir holding a control socket placeholder
// for each session id.
func runtimeDir(t *testing.T, ids ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, id := range ids {
		p := control.SocketPath(dir, control.SessionID(id))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, nil, 0o600))
	}
	return dir
}

// dialed returns a Client over a mock transport whose hello succeeded.
func dialed(t *testing.T) (*control.Client, *controlmocks.MockTransport) {
	t.Helper()
	tr := controlmocks.NewMockTransport(t)
	d := controlmocks.NewMockDialer(t)
	d.EXPECT().Dial(mock.Anything, mock.Anything).Return(tr, nil).Once()
	tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: control.OpHello}).Return(helloReply, nil).Once()
	c, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(runtimeDir(t, "demo")))
	require.NoError(t, err)
	return c, tr
}

func TestDialSendsHelloFirst(t *testing.T) {
	tr := controlmocks.NewMockTransport(t)
	d := controlmocks.NewMockDialer(t)
	dir := runtimeDir(t, "demo")
	d.EXPECT().Dial(mock.Anything, control.SocketPath(dir, "demo")).Return(tr, nil).Once()
	tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: control.OpHello}).Return(helloReply, nil).Once()
	c, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(dir))
	require.NoError(t, err)
	h := c.Hello()
	assert.Equal(t, 1, h.Version)
	assert.Len(t, h.Commands, 2)
}

func TestDialIncompatibleVersion(t *testing.T) {
	for name, rep := range map[string]control.Reply{
		"v2":     {OK: true, V: 2},
		"v0":     {OK: true},
		"not ok": {OK: false, V: 1},
	} {
		t.Run(name, func(t *testing.T) {
			tr := controlmocks.NewMockTransport(t)
			d := controlmocks.NewMockDialer(t)
			d.EXPECT().Dial(mock.Anything, mock.Anything).Return(tr, nil).Once()
			tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(rep, nil).Once()
			tr.EXPECT().Close().Return(nil).Once()
			c, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(runtimeDir(t, "demo")))
			assert.ErrorIs(t, err, control.ErrIncompatibleVersion)
			assert.Nil(t, c)
		})
	}
}

func TestDialHelloTransportError(t *testing.T) {
	boom := errors.New("boom")
	tr := controlmocks.NewMockTransport(t)
	d := controlmocks.NewMockDialer(t)
	d.EXPECT().Dial(mock.Anything, mock.Anything).Return(tr, nil).Once()
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{}, boom).Once()
	tr.EXPECT().Close().Return(nil).Once()
	_, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(runtimeDir(t, "demo")))
	assert.ErrorIs(t, err, boom)
}

func TestDialDialerError(t *testing.T) {
	boom := errors.New("refused")
	d := controlmocks.NewMockDialer(t)
	d.EXPECT().Dial(mock.Anything, mock.Anything).Return(nil, boom).Once()
	_, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(runtimeDir(t, "demo")))
	assert.ErrorIs(t, err, boom)
}

func TestDialMissingSocket(t *testing.T) {
	d := controlmocks.NewMockDialer(t) // no expectations: Dial must not be called
	// Another session exists in the dir; "demo" must not fall back to it.
	_, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(runtimeDir(t, "other")))
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
}

func TestDialEmptyRuntimeDir(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	d := controlmocks.NewMockDialer(t)
	_, err := control.Dial(context.Background(), d, "demo")
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
}

func TestDialUsesXDGRuntimeDir(t *testing.T) {
	dir := runtimeDir(t, "demo")
	t.Setenv("XDG_RUNTIME_DIR", dir)
	tr := controlmocks.NewMockTransport(t)
	d := controlmocks.NewMockDialer(t)
	d.EXPECT().Dial(mock.Anything, control.SocketPath(dir, "demo")).Return(tr, nil).Once()
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(helloReply, nil).Once()
	_, err := control.Dial(context.Background(), d, "demo")
	assert.NoError(t, err)
}

func TestDialInvalidID(t *testing.T) {
	d := controlmocks.NewMockDialer(t)
	_, err := control.Dial(context.Background(), d, "../x", control.WithRuntimeDir(t.TempDir()))
	assert.ErrorIs(t, err, control.ErrInvalidArgument)
}

func TestDoRefusesQuitAndAdmin(t *testing.T) {
	c, _ := dialed(t) // no further RoundTrip expected
	for _, a := range []string{
		"quit", " quit", "output-add 800x600", "output-add",
		";quit", "quit;", "a; quit", "a;quit;b", "  ;  quit  ;  ",
		"focus-workspace 1; output-add 800x600", "output-add 1x1;focus-workspace 1",
		"a;;b; quit",
	} {
		_, err := c.Do(context.Background(), a)
		assert.ErrorIs(t, err, control.ErrNotAllowed, a)
	}
	// Still usable and not closed by a refusal.
	_, err := c.Do(context.Background(), "")
	assert.ErrorIs(t, err, control.ErrInvalidArgument)
}

func TestDoBuildsRequest(t *testing.T) {
	c, tr := dialed(t)
	want := control.Request{
		Op: control.OpDo, Action: "focus-workspace 2", Wait: control.Presented,
		Until: control.FocusedApp("foot"), Timeout: "300ms", Target: "mark:N", Shot: []string{"HEADLESS-1"},
	}
	tr.EXPECT().RoundTrip(mock.Anything, want).Return(control.Reply{OK: true, Done: control.Presented}, nil).Once()
	rep, err := c.Do(context.Background(), "focus-workspace 2",
		control.Wait(control.Presented), control.WithUntil(control.FocusedApp("foot")),
		control.Timeout(300*time.Millisecond), control.Target("N"), control.WithShot("HEADLESS-1"))
	require.NoError(t, err)
	assert.True(t, rep.OK)
}

func TestWithShotAllOutputs(t *testing.T) {
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: control.OpDo, Action: "x", Shot: true}).
		Return(control.Reply{OK: true}, nil).Once()
	_, err := c.Do(context.Background(), "x", control.WithShot())
	require.NoError(t, err)
}

func TestInjectRequests(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		call func(c *control.Client) (control.Reply, error)
		want control.Request
	}{
		{"key", func(c *control.Client) (control.Reply, error) { return c.Key(ctx, "Super+Return") },
			control.Request{Op: "inject", Kind: "key", Combo: "Super+Return"}},
		{"press", func(c *control.Client) (control.Reply, error) { return c.Press(ctx, "Shift") },
			control.Request{Op: "inject", Kind: "press", Combo: "Shift"}},
		{"release", func(c *control.Client) (control.Reply, error) { return c.Release(ctx, "Shift") },
			control.Request{Op: "inject", Kind: "release", Combo: "Shift"}},
		{"type", func(c *control.Client) (control.Reply, error) { return c.Type(ctx, "x") },
			control.Request{Op: "inject", Kind: "type", Text: "x"}},
		{"move", func(c *control.Client) (control.Reply, error) { return c.PointerMove(ctx, 10, -20) },
			control.Request{Op: "inject", Kind: "pointer", Cmd: "move", Args: []string{"10", "-20"}}},
		{"click", func(c *control.Client) (control.Reply, error) { return c.PointerClick(ctx, "left") },
			control.Request{Op: "inject", Kind: "pointer", Cmd: "click", Args: []string{"left"}}},
		{"down", func(c *control.Client) (control.Reply, error) { return c.PointerDown(ctx, "right") },
			control.Request{Op: "inject", Kind: "pointer", Cmd: "down", Args: []string{"right"}}},
		{"up", func(c *control.Client) (control.Reply, error) { return c.PointerUp(ctx, "middle") },
			control.Request{Op: "inject", Kind: "pointer", Cmd: "up", Args: []string{"middle"}}},
		{"swipe", func(c *control.Client) (control.Reply, error) {
			return c.Swipe(ctx, 4, "down", control.Wait(control.Presented))
		},
			control.Request{Op: "inject", Kind: "swipe", Fingers: 4, Dir: "down", Wait: "presented"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, tr := dialed(t)
			tr.EXPECT().RoundTrip(mock.Anything, tt.want).Return(control.Reply{OK: true}, nil).Once()
			_, err := tt.call(c)
			require.NoError(t, err)
		})
	}
}

func TestStateAndShotRequests(t *testing.T) {
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: "query", What: "state"}).
		Return(control.Reply{OK: true, State: control.State{Output: "X"}}, nil).Once()
	st, err := c.State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "X", st.Output)

	tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: "shot", Outputs: []string{"tv"}, Inline: true, Timeout: "2s"}).
		Return(control.Reply{OK: true, Shots: []control.Shot{{Output: "tv", Seq: 1}}}, nil).Once()
	shots, err := c.Shot(context.Background(), []string{"tv"}, true, 2*time.Second)
	require.NoError(t, err)
	require.Len(t, shots, 1)
}

func TestValidationSendsNothing(t *testing.T) {
	ctx := context.Background()
	long := strings.Repeat("a", 257)
	tests := map[string]func(c *control.Client) error{
		"empty combo": func(c *control.Client) error { _, err := c.Key(ctx, ""); return err },
		"combo 257":   func(c *control.Client) error { _, err := c.Press(ctx, long); return err },
		"empty text":  func(c *control.Client) error { _, err := c.Type(ctx, ""); return err },
		"text 4097":   func(c *control.Client) error { _, err := c.Type(ctx, strings.Repeat("é", 4097)); return err },
		"fingers 2":   func(c *control.Client) error { _, err := c.Swipe(ctx, 2, "up"); return err },
		"fingers 5":   func(c *control.Client) error { _, err := c.Swipe(ctx, 5, "up"); return err },
		"bad dir":     func(c *control.Client) error { _, err := c.Swipe(ctx, 3, "sideways"); return err },
		"bad button":  func(c *control.Client) error { _, err := c.PointerClick(ctx, "back"); return err },
		"timeout >5m": func(c *control.Client) error { _, err := c.Do(ctx, "x", control.Timeout(6*time.Minute)); return err },
		"shot >5m":    func(c *control.Client) error { _, err := c.Shot(ctx, nil, false, time.Hour); return err },
		"bad wait":    func(c *control.Client) error { _, err := c.Do(ctx, "x", control.Wait("later")); return err },
		"bad until": func(c *control.Client) error {
			_, err := c.Do(ctx, "x", control.WithUntil("focused app_id=a b"))
			return err
		},
		"target inject": func(c *control.Client) error { _, err := c.Key(ctx, "A", control.Target("m")); return err },
		"bad target":    func(c *control.Client) error { _, err := c.Do(ctx, "x", control.Target("a b")); return err },
		"newline":       func(c *control.Client) error { _, err := c.Do(ctx, "x\ny"); return err },
	}
	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			c, _ := dialed(t) // any RoundTrip would fail the mock
			assert.ErrorIs(t, call(c), control.ErrInvalidArgument)
		})
	}
	// Boundary values are accepted.
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{OK: true}, nil).Twice()
	_, err := c.Key(ctx, strings.Repeat("a", 256))
	require.NoError(t, err)
	_, err = c.Type(ctx, strings.Repeat("é", 4096))
	require.NoError(t, err)
}

func TestTransportErrorClosesClient(t *testing.T) {
	boom := errors.New("broken pipe")
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{}, boom).Once()
	tr.EXPECT().Close().Return(nil).Once()
	_, err := c.Type(context.Background(), "x")
	assert.ErrorIs(t, err, boom)
	// Nothing is re-sent: further calls fail without touching the transport.
	_, err = c.Type(context.Background(), "x")
	assert.ErrorIs(t, err, control.ErrClosed)
	_, err = c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrClosed)
	assert.NoError(t, c.Close())
}

func TestBareContextErrorKeepsClientOpen(t *testing.T) {
	c, tr := dialed(t)
	ctx, cancel := context.WithCancel(context.Background())
	// The client's own gate rejects an already-ended ctx, so the cancel
	// lands while the transport holds the call.
	tr.EXPECT().RoundTrip(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, _ control.Request) (control.Reply, error) {
			cancel()
			return control.Reply{}, ctx.Err()
		}).Once()
	_, err := c.Type(ctx, "x")
	assert.ErrorIs(t, err, context.Canceled)
	tr.EXPECT().RoundTrip(context.Background(), mock.Anything).Return(control.Reply{OK: true}, nil).Once()
	_, err = c.Type(context.Background(), "x")
	require.NoError(t, err)
}

func TestWrappedContextErrorClosesClient(t *testing.T) {
	c, tr := dialed(t)
	ctx, cancel := context.WithCancel(context.Background())
	tr.EXPECT().RoundTrip(ctx, mock.Anything).RunAndReturn(
		func(ctx context.Context, _ control.Request) (control.Reply, error) {
			cancel()
			return control.Reply{}, fmt.Errorf("%w: x", ctx.Err())
		}).Once()
	tr.EXPECT().Close().Return(nil).Once()
	_, err := c.Type(ctx, "x")
	assert.ErrorIs(t, err, context.Canceled)
	_, err = c.Type(context.Background(), "x")
	assert.ErrorIs(t, err, control.ErrClosed)
}

func TestProtocolErrorClosesClient(t *testing.T) {
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{}, control.ErrProtocol).Once()
	tr.EXPECT().Close().Return(nil).Once()
	_, err := c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrProtocol)
	_, err = c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrClosed)
}

func TestTimeoutReplyReturnsPartialAndErrTimeout(t *testing.T) {
	c, tr := dialed(t)
	partial := control.Reply{ID: 4, Done: control.Presented, Late: []uint64{}, ErrorCode: "timeout",
		State: control.State{Output: "HEADLESS-1"}}
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(partial, nil).Once() // exactly one
	rep, err := c.Do(context.Background(), "focus-workspace 1", control.WithUntil(control.FocusedApp("nope")))
	assert.ErrorIs(t, err, control.ErrTimeout)
	assert.Equal(t, "HEADLESS-1", rep.State.Output)
	assert.Equal(t, control.Presented, rep.Done)

	// A server-side failure leaves the client usable.
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{OK: true}, nil).Once()
	_, err = c.State(context.Background())
	assert.NoError(t, err)
}

func TestServerErrorsMapToSentinels(t *testing.T) {
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).
		Return(control.Reply{ErrorCode: "unknown-command"}, nil).Once()
	_, err := c.Do(context.Background(), "no-such-action")
	assert.ErrorIs(t, err, control.ErrUnknownCommand)
}

func TestCloseIsIdempotent(t *testing.T) {
	c, tr := dialed(t)
	tr.EXPECT().Close().Return(nil).Once()
	assert.NoError(t, c.Close())
	assert.NoError(t, c.Close())
	_, err := c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrClosed)
}

func TestDoChainsOfAllowedActionsAreSent(t *testing.T) {
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: control.OpDo, Action: "focus-workspace 1; focus-column-left"}).
		Return(control.Reply{OK: true}, nil).Once()
	_, err := c.Do(context.Background(), "  focus-workspace 1; focus-column-left  ")
	require.NoError(t, err)
}

func TestHelloIsADeepCopyAndAdminSetIsPrivate(t *testing.T) {
	c, _ := dialed(t) // any RoundTrip would fail the mock
	h := c.Hello()
	for i := range h.Commands {
		h.Commands[i].Kind = "action" // try to demote admin commands
		h.Commands[i].Name = "renamed"
		for j := range h.Commands[i].Caps {
			h.Commands[i].Caps[j] = "x"
		}
	}
	h.Commands = nil
	h.Caps[0] = "mutated"

	assert.Equal(t, "read", c.Hello().Caps[0])
	require.Len(t, c.Hello().Commands, 2)
	_, err := c.Do(context.Background(), "output-add 800x600")
	assert.ErrorIs(t, err, control.ErrNotAllowed)
}

func TestHelloMutationRace(t *testing.T) {
	c, _ := dialed(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := c.Hello()
			for j := range h.Commands {
				h.Commands[j].Kind = "x"
			}
			_, err := c.Do(context.Background(), "output-add 1x1")
			assert.ErrorIs(t, err, control.ErrNotAllowed)
		}()
	}
	wg.Wait()
}

func TestExplicitEmptyOptionsAreErrors(t *testing.T) {
	ctx := context.Background()
	tests := map[string]control.ReqOption{
		"empty wait":      control.Wait(""),
		"empty until":     control.WithUntil(""),
		"empty target":    control.Target(""),
		"zero timeout":    control.Timeout(0),
		"negative":        control.Timeout(-time.Second),
		"bad target":      control.Target("a:b"),
		"long target":     control.Target(strings.Repeat("a", 65)),
		"unknown until":   control.WithUntil("focused window=1"),
		"empty shot name": control.WithShot(""),
		"mixed shot name": control.WithShot("tv", ""),
	}
	for name, opt := range tests {
		t.Run(name, func(t *testing.T) {
			c, _ := dialed(t)
			_, err := c.Do(ctx, "focus-workspace 1", opt)
			assert.ErrorIs(t, err, control.ErrInvalidArgument)
		})
	}
	t.Run("target on inject", func(t *testing.T) {
		c, _ := dialed(t)
		_, err := c.Key(ctx, "A", control.Target("m"))
		assert.ErrorIs(t, err, control.ErrInvalidArgument)
		_, err = c.Key(ctx, "A", control.Target(""))
		assert.ErrorIs(t, err, control.ErrInvalidArgument)
	})
	t.Run("empty shot output", func(t *testing.T) {
		c, _ := dialed(t)
		_, err := c.Shot(ctx, []string{""}, false, 0)
		assert.ErrorIs(t, err, control.ErrInvalidArgument)
	})
}

func TestWithShotSnapshotsOutputs(t *testing.T) {
	c, tr := dialed(t)
	outs := []string{"tv"}
	opt := control.WithShot(outs...)
	outs[0] = "mutated"
	tr.EXPECT().RoundTrip(mock.Anything, control.Request{Op: control.OpDo, Action: "x", Shot: []string{"tv"}}).
		Return(control.Reply{OK: true}, nil).Once()
	_, err := c.Do(context.Background(), "x", opt)
	require.NoError(t, err)
}

func TestRequestSizeLimit(t *testing.T) {
	c, tr := dialed(t) // an oversize request must not reach the transport
	big := strings.Repeat("a", control.MaxRequestBytes)
	_, err := c.Do(context.Background(), big)
	assert.ErrorIs(t, err, control.ErrInvalidArgument)
	_, err = c.Shot(context.Background(), []string{big}, false, 0)
	assert.ErrorIs(t, err, control.ErrInvalidArgument)

	// Just under the limit still goes out: key + newline overhead is counted.
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{OK: true}, nil).Once()
	ok := strings.Repeat("a", control.MaxRequestBytes-200)
	_, err = c.Do(context.Background(), ok)
	require.NoError(t, err)

	line, err := control.EncodeRequestLine(control.Request{Op: "do", Action: strings.Repeat("a", control.MaxRequestBytes-30)})
	if err == nil {
		assert.Less(t, len(line), control.MaxRequestBytes)
	}
	_, err = control.EncodeRequestLine(control.Request{Op: "do", Action: strings.Repeat("a", control.MaxRequestBytes)})
	assert.ErrorIs(t, err, control.ErrInvalidArgument)
}

func TestDialRuntimeDirChecks(t *testing.T) {
	d := controlmocks.NewMockDialer(t) // never called
	_, err := control.Dial(context.Background(), d, "demo", control.WithRuntimeDir("relative/dir"))
	assert.ErrorIs(t, err, control.ErrInvalidArgument)

	// Symlinked socket node.
	dir := runtimeDir(t, "real")
	sock := control.SocketPath(dir, "real")
	link := control.SocketPath(dir, "demo")
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
	require.NoError(t, os.Symlink(sock, link))
	_, err = control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(dir))
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
	assert.Contains(t, err.Error(), "symbolic link")

	// Symlinked session directory.
	dir2 := runtimeDir(t, "real")
	require.NoError(t, os.Symlink(filepath.Dir(control.SocketPath(dir2, "real")),
		filepath.Join(dir2, "neferwl", "sessions", "demo")))
	_, err = control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(dir2))
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
	assert.Contains(t, err.Error(), "symbolic link")

	// Symlinked sessions directory.
	dir3 := t.TempDir()
	other := runtimeDir(t, "demo")
	require.NoError(t, os.MkdirAll(filepath.Join(dir3, "neferwl"), 0o700))
	require.NoError(t, os.Symlink(filepath.Join(other, "neferwl", "sessions"), filepath.Join(dir3, "neferwl", "sessions")))
	_, err = control.Dial(context.Background(), d, "demo", control.WithRuntimeDir(dir3))
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
}

func TestQueuedCallWithEndedContextDoesNotTouchTransportOrCloseClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, tr := dialed(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).RunAndReturn(
			func(context.Context, control.Request) (control.Reply, error) {
				close(entered)
				<-release
				return control.Reply{OK: true}, nil
			}).Once()
		first := make(chan error, 1)
		go func() { _, err := c.State(context.Background()); first <- err }()
		<-entered // the first call holds the turn

		ctx, cancel := context.WithCancel(context.Background())
		second := make(chan error, 1)
		go func() { _, err := c.State(ctx); second <- err }()
		synctest.Wait() // queued behind the first
		cancel()
		assert.ErrorIs(t, <-second, context.Canceled)

		close(release)
		require.NoError(t, <-first)

		// Not closed: a later call goes through.
		tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{OK: true}, nil).Once()
		_, err := c.State(context.Background())
		assert.NoError(t, err)
	})
}

func TestAlreadyEndedContextNeverReachesTransport(t *testing.T) {
	c, _ := dialed(t) // any RoundTrip would fail the mock
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.State(ctx)
	assert.ErrorIs(t, err, context.Canceled)
	_, err = c.Type(ctx, "x")
	assert.ErrorIs(t, err, context.Canceled)
}

func TestCloseInterruptsInFlightCallWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, tr := dialed(t)
		entered := make(chan struct{})
		unblock := make(chan struct{})
		tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).RunAndReturn(
			func(context.Context, control.Request) (control.Reply, error) {
				close(entered)
				<-unblock
				return control.Reply{}, errors.New("use of closed connection")
			}).Once()
		tr.EXPECT().Close().RunAndReturn(func() error { close(unblock); return nil }).Once()

		errc := make(chan error, 1)
		go func() { _, err := c.State(context.Background()); errc <- err }()
		<-entered
		require.NoError(t, c.Close()) // returns while the call is in flight
		assert.ErrorIs(t, <-errc, control.ErrClosed)
		assert.NoError(t, c.Close(), "idempotent")
		_, err := c.State(context.Background())
		assert.ErrorIs(t, err, control.ErrClosed)
	})
}

func TestCloseWakesQueuedCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, tr := dialed(t)
		entered := make(chan struct{})
		unblock := make(chan struct{})
		tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).RunAndReturn(
			func(context.Context, control.Request) (control.Reply, error) {
				close(entered)
				<-unblock
				return control.Reply{}, errors.New("closed")
			}).Once()
		tr.EXPECT().Close().RunAndReturn(func() error { close(unblock); return nil }).Once()

		go func() { _, _ = c.State(context.Background()) }()
		<-entered
		queued := make(chan error, 1)
		go func() { _, err := c.State(context.Background()); queued <- err }()
		synctest.Wait()
		require.NoError(t, c.Close())
		assert.ErrorIs(t, <-queued, control.ErrClosed)
	})
}

func TestConcurrentCallsAndCloseAreRaceFree(t *testing.T) {
	c, tr := dialed(t)
	tr.EXPECT().RoundTrip(mock.Anything, mock.Anything).Return(control.Reply{OK: true}, nil).Maybe()
	tr.EXPECT().Close().Return(nil).Once()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, err := c.State(context.Background())
				if err != nil {
					assert.ErrorIs(t, err, control.ErrClosed)
					return
				}
			}
		}()
	}
	wg.Add(2)
	go func() { defer wg.Done(); _ = c.Close() }()
	go func() { defer wg.Done(); _ = c.Close() }()
	wg.Wait()
}

func TestTargetWindow(t *testing.T) {
	ctx := context.Background()
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpDo, func(control.Request) control.Reply {
		return control.Reply{OK: true, Done: control.Committed}
	})
	c, err := unixsock.Dial(ctx, "demo", control.WithRuntimeDir(s.RuntimeDir()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })

	_, err = c.Do(ctx, "close-window", control.TargetWindow(^uint64(0)))
	require.NoError(t, err)
	requests := s.Requests()
	require.Len(t, requests, 2)
	assert.Equal(t, control.OpDo, requests[1].Op)
	assert.Equal(t, "id:18446744073709551615", requests[1].Target)

	for _, opts := range [][]control.ReqOption{
		{control.TargetWindow(0)},
		{control.Target("mark"), control.TargetWindow(1)},
		{control.TargetWindow(1), control.Target("mark")},
	} {
		_, err := c.Do(ctx, "close-window", opts...)
		require.ErrorIs(t, err, control.ErrInvalidArgument)
	}
	_, err = c.Key(ctx, "A", control.TargetWindow(1))
	require.ErrorIs(t, err, control.ErrInvalidArgument)
	assert.Equal(t, requests, s.Requests(), "invalid options must not send requests")
}

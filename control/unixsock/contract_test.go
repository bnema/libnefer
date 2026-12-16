package unixsock_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
	"bnema.dev/libnefer/control/unixsock"
)

const wireGlob = "../testdata/wire/*.jsonl"

func wireFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(wireGlob)
	require.NoError(t, err)
	require.NotEmpty(t, files)
	return files
}

func dial(t *testing.T, s *controltest.Server, id string) *control.Client {
	t.Helper()
	c, err := unixsock.Dial(context.Background(), id, control.WithRuntimeDir(s.RuntimeDir()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func okAll(s *controltest.Server) {
	h := func(control.Request) control.Reply { return control.Reply{OK: true, Done: control.Committed} }
	for _, op := range []string{control.OpQuery, control.OpDo, control.OpInject, control.OpShot} {
		s.Handle(op, h)
	}
}

// lastRequest returns the request the server received last, which must be
// the n-th (hello is the first).
func lastRequest(t *testing.T, s *controltest.Server, n int) control.Request {
	t.Helper()
	reqs := s.Requests()
	require.Len(t, reqs, n)
	return reqs[n-1]
}

func TestContractHello(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	c := dial(t, s, "demo")
	assert.Equal(t, 1, c.Hello().Version)
	assert.Equal(t, []control.Request{{ID: 1, Op: "hello"}}, s.Requests())
}

func TestContractState(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wireFiles(t)...)
	c := dial(t, s, "demo")
	st, err := c.State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "HEADLESS-1", st.Output)
	assert.Equal(t, control.Request{ID: 2, Op: "query", What: "state"}, lastRequest(t, s, 2))
}

func TestContractDoWaitLevelsAndUntil(t *testing.T) {
	for _, level := range []control.WaitLevel{control.Committed, control.Settled, control.Presented} {
		t.Run(string(level), func(t *testing.T) {
			s := controltest.NewServer(t, "demo")
			okAll(s)
			c := dial(t, s, "demo")
			_, err := c.Do(context.Background(), "focus-workspace 2", control.Wait(level))
			require.NoError(t, err)
			assert.Equal(t, level, lastRequest(t, s, 2).Wait)
		})
	}
	for _, u := range []control.Until{
		control.WindowMappedApp("foot"), control.WindowMappedMark("m1"),
		control.FocusedApp("foot"), control.FocusedMark("m1"), control.Unmapped(7),
	} {
		t.Run(string(u), func(t *testing.T) {
			s := controltest.NewServer(t, "demo")
			okAll(s)
			c := dial(t, s, "demo")
			_, err := c.Do(context.Background(), "focus-workspace 2", control.WithUntil(u), control.Target("m1"), control.Timeout(1500*time.Millisecond))
			require.NoError(t, err)
			got := lastRequest(t, s, 2)
			assert.Equal(t, u, got.Until)
			assert.Equal(t, "1.5s", got.Timeout)
			assert.Equal(t, "mark:m1", got.Target)
			assert.Contains(t, string(s.RawRequests()[1]), `"until":"`+string(u)+`"`)
		})
	}
}

func TestContractInjectEachKind(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		call func(*control.Client) error
		want string
	}{
		{"key", func(c *control.Client) error { _, err := c.Key(ctx, "Super+Return"); return err }, `{"op":"inject","kind":"key","combo":"Super+Return"}`},
		{"press", func(c *control.Client) error { _, err := c.Press(ctx, "Shift"); return err }, `{"op":"inject","kind":"press","combo":"Shift"}`},
		{"release", func(c *control.Client) error { _, err := c.Release(ctx, "Shift"); return err }, `{"op":"inject","kind":"release","combo":"Shift"}`},
		{"type", func(c *control.Client) error { _, err := c.Type(ctx, "héllo"); return err }, `{"op":"inject","kind":"type","text":"héllo"}`},
		{"move", func(c *control.Client) error { _, err := c.PointerMove(ctx, 10, 20); return err }, `{"op":"inject","kind":"pointer","cmd":"move","args":["10","20"]}`},
		{"click", func(c *control.Client) error { _, err := c.PointerClick(ctx, "left"); return err }, `{"op":"inject","kind":"pointer","cmd":"click","args":["left"]}`},
		{"down", func(c *control.Client) error { _, err := c.PointerDown(ctx, "right"); return err }, `{"op":"inject","kind":"pointer","cmd":"down","args":["right"]}`},
		{"up", func(c *control.Client) error { _, err := c.PointerUp(ctx, "middle"); return err }, `{"op":"inject","kind":"pointer","cmd":"up","args":["middle"]}`},
		{"swipe", func(c *control.Client) error { _, err := c.Swipe(ctx, 3, "left"); return err }, `{"op":"inject","kind":"swipe","fingers":3,"dir":"left"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := controltest.NewServer(t, "demo")
			okAll(s)
			c := dial(t, s, "demo")
			require.NoError(t, tt.call(c))
			raw := s.RawRequests()
			require.Len(t, raw, 2)
			assert.JSONEq(t, withID(t, tt.want, 2), string(raw[1]))
		})
	}
}

func withID(t *testing.T, line string, id int) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &m))
	m["id"] = id
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return string(b)
}

func TestContractShots(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wireFiles(t)...)
	c := dial(t, s, "demo")
	ctx := context.Background()

	shots, err := c.Shot(ctx, nil, true, 0)
	require.NoError(t, err)
	require.Len(t, shots, 1)
	assert.Equal(t, "HEADLESS-1", shots[0].Output)
	assert.Equal(t, "\x89PNG", string(shots[0].PNG[:4]))
	assert.JSONEq(t, `{"id":2,"op":"shot","inline":true}`, string(s.RawRequests()[1]))

	rep, err := c.Do(ctx, "focus-workspace 1", control.Wait(control.Presented), control.WithShot("HEADLESS-1"))
	require.NoError(t, err)
	require.Len(t, rep.Shots, 1)
	assert.Empty(t, rep.Shots[0].PNG)
	assert.JSONEq(t, `{"id":3,"op":"do","action":"focus-workspace 1","wait":"presented","shot":["HEADLESS-1"]}`, string(s.RawRequests()[2]))

	// shot:true was never recorded: strict replay refuses it, with a diagnostic.
	_, err = c.Do(ctx, "focus-workspace 1", control.WithShot())
	assert.ErrorIs(t, err, control.ErrBadRequest)
	assert.Contains(t, string(s.RawRequests()[3]), `"shot":true`)
}

func TestContractShotTrueWithScriptedReply(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpDo, func(req control.Request) control.Reply {
		assert.Equal(t, true, req.Shot)
		return control.Reply{OK: true, Done: control.Presented, Shots: []control.Shot{{Output: "a", Seq: 1}, {Output: "b", Seq: 1}}}
	})
	c := dial(t, s, "demo")
	rep, err := c.Do(context.Background(), "focus-workspace 1", control.WithShot())
	require.NoError(t, err)
	assert.Len(t, rep.Shots, 2)
}

func TestContractFailureReplies(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wireFiles(t)...)
	c := dial(t, s, "demo")
	ctx := context.Background()

	_, err := c.Do(ctx, "no-such-action")
	assert.ErrorIs(t, err, control.ErrUnknownCommand)

	rep, err := c.Do(ctx, "focus-workspace 1", control.WithUntil(control.FocusedApp("nonexistent")), control.Timeout(300*time.Millisecond))
	assert.ErrorIs(t, err, control.ErrTimeout)
	assert.Equal(t, "HEADLESS-1", rep.State.Output)

	// The client stays usable after server-side failures.
	_, err = c.State(ctx)
	assert.NoError(t, err)
}

func TestContractTargetAndNoTarget(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wireFiles(t)...)
	c := dial(t, s, "demo")
	ctx := context.Background()

	rep, err := c.Do(ctx, "close-window", control.Target("fx"), control.Wait(control.Settled))
	require.NoError(t, err)
	assert.True(t, rep.OK)
	assert.Contains(t, string(s.RawRequests()[1]), `"target":"mark:fx"`)

	rep, err = c.Do(ctx, "close-window", control.Target("nobody"))
	assert.ErrorIs(t, err, control.ErrNoTarget)
	assert.False(t, rep.OK)
	assert.Equal(t, control.Committed, rep.Done)
	assert.Contains(t, string(s.RawRequests()[2]), `"target":"mark:nobody"`)

	// A refused target does not close the client.
	_, err = c.State(ctx)
	assert.NoError(t, err)
}

func TestContractSilentServerHitsContextDeadline(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	c := dial(t, s, "demo")
	s.SetBehavior(control.OpQuery, controltest.Behavior{Silent: true})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.State(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	_, err = c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrClosed)
	assert.Len(t, s.Requests(), 2, "nothing re-sent")
}

func TestContractWrongReplyID(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	c := dial(t, s, "demo")
	s.SetBehavior(control.OpInject, controltest.Behavior{WrongID: true})
	_, err := c.Type(context.Background(), "x")
	assert.ErrorIs(t, err, control.ErrProtocol)
	_, err = c.Type(context.Background(), "x")
	assert.ErrorIs(t, err, control.ErrClosed)
	assert.Len(t, s.Requests(), 2)
}

func TestContractGarbageReply(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	c := dial(t, s, "demo")
	s.SetBehavior(control.OpQuery, controltest.Behavior{Garbage: true})
	_, err := c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrProtocol)
}

func TestContractIncompatibleHelloWritesNothingElse(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpHello, func(control.Request) control.Reply { return control.Reply{OK: true, V: 2} })
	c, err := unixsock.Dial(context.Background(), "demo", control.WithRuntimeDir(s.RuntimeDir()))
	assert.ErrorIs(t, err, control.ErrIncompatibleVersion)
	assert.Nil(t, c)
	assert.Equal(t, []control.Request{{ID: 1, Op: "hello"}}, s.Requests())
}

func TestContractSessionAbsent(t *testing.T) {
	dir := t.TempDir()
	_, err := unixsock.Dial(context.Background(), "demo", control.WithRuntimeDir(dir))
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "neferwl", "sessions", "demo"), 0o700))
	_, err = unixsock.Dial(context.Background(), "demo", control.WithRuntimeDir(dir))
	assert.ErrorIs(t, err, control.ErrSessionNotFound, "directory without a socket")
}

func TestContractTwoSessionsSameRuntimeDir(t *testing.T) {
	a := controltest.NewServer(t, "a")
	b := controltest.NewServer(t, "b", controltest.WithRuntimeDir(a.RuntimeDir()))
	require.Equal(t, a.RuntimeDir(), b.RuntimeDir())
	okAll(a)
	okAll(b)

	ca := dial(t, a, "a")
	_, err := ca.Type(context.Background(), "x")
	require.NoError(t, err)
	_, err = ca.State(context.Background())
	require.NoError(t, err)
	assert.Len(t, a.Requests(), 3)
	assert.Empty(t, b.Requests(), "client for a never writes to b")

	cb := dial(t, b, "b")
	_, err = cb.Key(context.Background(), "A")
	require.NoError(t, err)
	assert.Len(t, b.Requests(), 2)
	assert.Len(t, a.Requests(), 3)
}

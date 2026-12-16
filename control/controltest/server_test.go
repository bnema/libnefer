package controltest_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
	"bnema.dev/libnefer/control/unixsock"
)

func dial(t *testing.T, s *controltest.Server, id string) *control.Client {
	t.Helper()
	c, err := unixsock.Dial(context.Background(), id, control.WithRuntimeDir(s.RuntimeDir()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestSocketLocationAndHello(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	assert.Equal(t, control.SocketPath(s.RuntimeDir(), "demo"), s.SocketPath())
	assert.LessOrEqual(t, len(s.SocketPath()), 108)
	c := dial(t, s, "demo")
	assert.Equal(t, 1, c.Hello().Version)
	reqs := s.Requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, control.OpHello, reqs[0].Op)
	assert.Equal(t, int64(1), reqs[0].ID)
}

func TestScriptedHandlerAndRecording(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpQuery, func(req control.Request) control.Reply {
		return control.Reply{OK: true, Done: control.Committed, State: control.State{Output: "X-" + req.What}}
	})
	c := dial(t, s, "demo")
	st, err := c.State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "X-state", st.Output)
	_, err = c.Type(context.Background(), "x") // no script for inject
	assert.ErrorIs(t, err, control.ErrBadRequest)
	reqs := s.Requests()
	require.Len(t, reqs, 3)
	assert.Equal(t, "inject", reqs[2].Op)
	assert.JSONEq(t, `{"id":3,"op":"inject","kind":"type","text":"x"}`, string(s.RawRequests()[2]))
}

func TestReplayServesRecordedReplies(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	files, err := filepath.Glob("../testdata/wire/*.jsonl")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	s.Replay(files...)
	c := dial(t, s, "demo")
	ctx := context.Background()

	assert.Contains(t, commandNames(c), "output-add")

	st, err := c.State(ctx)
	require.NoError(t, err)
	assert.Len(t, st.Workspaces, 1)

	rep, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Settled))
	require.NoError(t, err)
	assert.Equal(t, control.Settled, rep.Done)

	rep, err = c.Do(ctx, "focus-workspace 1", control.WithUntil(control.FocusedApp("nonexistent")), control.Timeout(300*time.Millisecond))
	assert.ErrorIs(t, err, control.ErrTimeout)
	assert.Equal(t, control.Presented, rep.Done)

	_, err = c.Do(ctx, "no-such-action")
	assert.ErrorIs(t, err, control.ErrUnknownCommand)

	_, err = c.Type(ctx, "x")
	require.NoError(t, err)
	_, err = c.PointerMove(ctx, 10, 20)
	require.NoError(t, err)

	shots, err := c.Shot(ctx, nil, true, 0)
	require.NoError(t, err)
	require.Len(t, shots, 1)
	assert.NotEmpty(t, shots[0].PNG)

	rep, err = c.Do(ctx, "focus-workspace 1", control.Wait(control.Presented), control.WithShot("HEADLESS-1"))
	require.NoError(t, err)
	require.Len(t, rep.Shots, 1)
}

func commandNames(c *control.Client) []string {
	var out []string
	for _, cmd := range c.Hello().Commands {
		out = append(out, cmd.Name)
	}
	return out
}

// The recorded numeric-args request (id 8) is answered with id null; the
// replay must keep the null instead of rewriting it to the request's id.
func TestReplayNullIDBadRequestKept(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay("../testdata/wire/bad_request.jsonl")
	conn, err := net.Dial("unix", s.SocketPath())
	require.NoError(t, err)
	defer conn.Close()
	r := bufio.NewReader(conn)
	for i := 0; i < 2; i++ { // the connection stays open
		_, err = conn.Write([]byte(`{"id":8,"op":"inject","kind":"pointer","cmd":"move","args":[10,20]}` + "\n"))
		require.NoError(t, err)
		line, err := r.ReadBytes('\n')
		require.NoError(t, err)
		var m map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(line, &m))
		assert.Equal(t, "null", string(m["id"]))
		assert.JSONEq(t, `"bad-request"`, string(m["error"]))
	}
}

func TestWrongIDBehavior(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	c := dial(t, s, "demo")
	s.SetBehavior(control.OpQuery, controltest.Behavior{WrongID: true})
	_, err := c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrProtocol)
	_, err = c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrClosed)
}

func TestGarbageBehavior(t *testing.T) {
	s := controltest.NewServer(t, "demo", controltest.WithBehavior(control.OpQuery, controltest.Behavior{Garbage: true}))
	c := dial(t, s, "demo")
	_, err := c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrProtocol)
}

func TestSilentServerHitsContextDeadline(t *testing.T) {
	s := controltest.NewServer(t, "demo", controltest.WithBehavior(control.OpQuery, controltest.Behavior{Silent: true}))
	c := dial(t, s, "demo")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.State(ctx)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	_, err = c.State(context.Background())
	assert.ErrorIs(t, err, control.ErrClosed)
}

func TestDelayBehavior(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpQuery, func(control.Request) control.Reply { return control.Reply{OK: true} })
	c := dial(t, s, "demo")
	s.SetBehavior(control.OpQuery, controltest.Behavior{Delay: 150 * time.Millisecond})
	start := time.Now()
	_, err := c.State(context.Background())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, time.Since(start), 140*time.Millisecond)
}

func TestIncompatibleHelloHandler(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpHello, func(control.Request) control.Reply { return control.Reply{OK: true, V: 2} })
	_, err := unixsock.Dial(context.Background(), "demo", control.WithRuntimeDir(s.RuntimeDir()))
	assert.ErrorIs(t, err, control.ErrIncompatibleVersion)
	reqs := s.Requests()
	require.Len(t, reqs, 1, "only hello is written")
	assert.Equal(t, control.OpHello, reqs[0].Op)
}

func TestTwoSessionsAreIsolated(t *testing.T) {
	a := controltest.NewServer(t, "a")
	b := controltest.NewServer(t, "b")
	assert.NotEqual(t, a.RuntimeDir(), b.RuntimeDir())
	dial(t, a, "a")
	assert.Len(t, a.Requests(), 1)
	assert.Empty(t, b.Requests())
}

func TestCloseIsIdempotent(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Close()
	s.Close()
	_, err := unixsock.Dial(context.Background(), "demo", control.WithRuntimeDir(s.RuntimeDir()))
	assert.Error(t, err)
}

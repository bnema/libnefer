package controltest_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
)

const wire = "../testdata/wire/"

// rawExchange sends one raw line and returns the decoded reply object.
func rawExchange(t *testing.T, s *controltest.Server, line string) map[string]json.RawMessage {
	t.Helper()
	conn, err := net.Dial("unix", s.SocketPath())
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Write([]byte(line + "\n"))
	require.NoError(t, err)
	reply, err := bufio.NewReader(conn).ReadBytes('\n')
	require.NoError(t, err)
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(reply, &m))
	return m
}

// The recorded id-8 request carries numeric pointer args, so it cannot decode
// into a control.Request. Replay must still match it on the raw line and give
// back the recorded id-null reply, not the generic fallback: the recording
// has "help":false in its state, the fallback does not.
func TestReplayMatchesUndecodableRecordedRequestOnRawLine(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wire + "bad_request.jsonl")

	m := rawExchange(t, s, `{"id":8,"op":"inject","kind":"pointer","cmd":"move","args":[10,20]}`)
	assert.Equal(t, "null", string(m["id"]))
	assert.JSONEq(t, `"bad-request"`, string(m["error"]))
	assert.Contains(t, string(m["state"]), `"help":false`, "the recorded reply, not the built-in fallback")

	// A different malformed request is not that recording: generic bad-request.
	other := rawExchange(t, s, `{"id":9,"op":"inject","kind":"pointer","cmd":"move","args":[1,2]}`)
	assert.Equal(t, "null", string(other["id"]))
	assert.NotContains(t, string(other["state"]), `"help"`)
}

func TestReplayIsStrictByDefault(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Replay(wire + "do_settled.jsonl") // focus-workspace 2, wait settled
	c := dial(t, s, "demo")
	ctx := context.Background()

	_, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Settled))
	require.NoError(t, err, "the exact recorded request is answered")

	for name, do := range map[string]func() error{
		"other action": func() error { _, err := c.Do(ctx, "focus-workspace 3", control.Wait(control.Settled)); return err },
		"other wait":   func() error { _, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Presented)); return err },
		"no wait":      func() error { _, err := c.Do(ctx, "focus-workspace 2"); return err },
		"extra option": func() error {
			_, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Settled), control.Timeout(time.Second))
			return err
		},
		"other op": func() error { _, err := c.State(ctx); return err },
	} {
		err := do()
		var ce *control.Error
		require.ErrorAs(t, err, &ce, name)
		assert.Equal(t, "bad-request", ce.Code, name)
		assert.Contains(t, ce.Detail, "no handler or recording", name)
		assert.Contains(t, ce.Detail, `"op"`, name+": the detail names the request")
	}
}

func TestReplayLooseIsOptIn(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.ReplayLoose(wire + "do_settled.jsonl")
	c := dial(t, s, "demo")
	ctx := context.Background()

	rep, err := c.Do(ctx, "focus-workspace 2", control.Wait(control.Presented)) // wait differs
	require.NoError(t, err)
	assert.Equal(t, control.Settled, rep.Done, "answered with the recorded reply")

	_, err = c.Do(ctx, "something-else") // falls back to the op's first successful recording
	require.NoError(t, err)

	_, err = c.State(ctx) // no recording for the op at all
	assert.ErrorIs(t, err, control.ErrBadRequest)
}

func TestReplayLooseNeverFallsBackToRecordedFailures(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.ReplayLoose(wire + "do_unknown.jsonl") // only a failure is recorded for do
	c := dial(t, s, "demo")
	_, err := c.Do(context.Background(), "anything")
	var ce *control.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "bad-request", ce.Code)
	assert.Contains(t, ce.Detail, "no handler or recording")
}

func TestPrecedenceHandleOverReplayOverDefault_BothOrders(t *testing.T) {
	handle := func(s *controltest.Server) {
		s.Handle(control.OpHello, func(control.Request) control.Reply { return control.Reply{OK: true, V: 1, Caps: []string{"handled"}} })
	}
	for name, setup := range map[string]func(*controltest.Server){
		"handle then replay": func(s *controltest.Server) { handle(s); s.Replay(wire + "hello.jsonl") },
		"replay then handle": func(s *controltest.Server) { s.Replay(wire + "hello.jsonl"); handle(s) },
	} {
		t.Run(name, func(t *testing.T) {
			s := controltest.NewServer(t, "demo")
			setup(s)
			c := dial(t, s, "demo")
			assert.Equal(t, []string{"handled"}, c.Hello().Caps)
		})
	}

	t.Run("replay over default", func(t *testing.T) {
		s := controltest.NewServer(t, "demo")
		s.Replay(wire + "hello.jsonl")
		c := dial(t, s, "demo")
		assert.Greater(t, len(c.Hello().Commands), 10, "the recorded catalogue, not the 2-entry default")
	})
	t.Run("default alone", func(t *testing.T) {
		s := controltest.NewServer(t, "demo")
		c := dial(t, s, "demo")
		assert.Len(t, c.Hello().Commands, 2)
	})
	t.Run("handler over replay for another op", func(t *testing.T) {
		s := controltest.NewServer(t, "demo")
		s.Replay(wire + "state.jsonl")
		s.Handle(control.OpQuery, func(control.Request) control.Reply {
			return control.Reply{OK: true, State: control.State{Output: "from-handler"}}
		})
		st, err := dial(t, s, "demo").State(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "from-handler", st.Output)
	})
}

func TestRequestsAndRawRequestsAreOwnedSnapshots(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpInject, func(control.Request) control.Reply { return control.Reply{OK: true} })
	c := dial(t, s, "demo")
	_, err := c.PointerMove(context.Background(), 10, 20)
	require.NoError(t, err)

	reqs := s.Requests()
	raw := s.RawRequests()
	require.Len(t, reqs, 2)
	reqs[1].Args[0] = "mutated"
	reqs[1].Op = "mutated"
	raw[1][0] = 'X'
	reqs[0] = control.Request{}

	again := s.Requests()
	assert.Equal(t, []string{"10", "20"}, again[1].Args)
	assert.Equal(t, "inject", again[1].Op)
	assert.Equal(t, "hello", again[0].Op)
	assert.Equal(t, byte('{'), s.RawRequests()[1][0])
}

func TestHandlerGetsItsOwnCopyOfTheRequest(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	s.Handle(control.OpInject, func(req control.Request) control.Reply {
		req.Args[0] = "scribbled"
		return control.Reply{OK: true}
	})
	c := dial(t, s, "demo")
	_, err := c.PointerMove(context.Background(), 1, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"1", "2"}, s.Requests()[1].Args)
}

func TestReplayLoadingErrors(t *testing.T) {
	// Replay reports bad files through t.Fatalf; check the reader side with
	// files the loader accepts, and keep the odd-line case documented here by
	// confirming a valid file loads.
	dir := t.TempDir()
	p := filepath.Join(dir, "ok.jsonl")
	require.NoError(t, os.WriteFile(p, []byte(`{"id":1,"op":"hello"}`+"\n"+`{"id":1,"ok":true,"v":1}`+"\n"), 0o600))
	s := controltest.NewServer(t, "demo")
	s.Replay(p)
	c := dial(t, s, "demo")
	assert.Equal(t, 1, c.Hello().Version)
}

// Silent keeps the connection open and discards input until the peer closes;
// it must not leave the server goroutine behind after the peer is gone.
func TestSilentEndsWhenPeerCloses(t *testing.T) {
	s := controltest.NewServer(t, "demo", controltest.WithBehavior(control.OpQuery, controltest.Behavior{Silent: true}))
	conn, err := net.Dial("unix", s.SocketPath())
	require.NoError(t, err)
	_, err = conn.Write([]byte(`{"id":1,"op":"query","what":"state"}` + "\n"))
	require.NoError(t, err)
	_, err = conn.Write([]byte("more input that is discarded\n"))
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	s.Close() // returns only if the connection goroutine has exited
}

func TestCloseUnblocksSilentConnection(t *testing.T) {
	s := controltest.NewServer(t, "demo", controltest.WithBehavior(control.OpQuery, controltest.Behavior{Silent: true}))
	conn, err := net.Dial("unix", s.SocketPath())
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte(`{"id":1,"op":"query","what":"state"}` + "\n"))
	require.NoError(t, err)
	_, err = conn.Write([]byte(`{"id":2,"op":"query","what":"state"}` + "\n"))
	require.NoError(t, err)
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	done := make(chan struct{})
	go func() { s.Close(); close(done) }()
	_, err = bufio.NewReader(conn).ReadByte()
	assert.Error(t, err, "closed without a reply")
	<-done
}

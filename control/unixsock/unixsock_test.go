package unixsock

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
)

// serve is a net.Pipe peer for synctest bubbles, where controltest.Server
// (real unix socket) cannot run; it stands in for the wire, not for a port
// interface.
//
// serve runs script against the server end of a pipe. script receives each
// request line decoded and returns the raw bytes to send back (nil = send
// nothing). It stops when the client closes.
func serve(t *testing.T, conn net.Conn, script func(n int, req control.Request) []byte) {
	t.Helper()
	go func() {
		defer conn.Close()
		sc := bufio.NewScanner(conn)
		for n := 1; sc.Scan(); n++ {
			var req control.Request
			if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
				return
			}
			if out := script(n, req); out != nil {
				if _, err := conn.Write(out); err != nil {
					return
				}
			}
		}
	}()
}

func pipeTransport(t *testing.T, script func(n int, req control.Request) []byte) *transport {
	t.Helper()
	c, s := net.Pipe()
	serve(t, s, script)
	tr := newTransport(c)
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

func okReply(id int64) []byte {
	b, _ := json.Marshal(map[string]any{"id": id, "ok": true, "done": "committed"})
	return append(b, '\n')
}

func TestIDsIncrement(t *testing.T) {
	var seen []int64
	tr := pipeTransport(t, func(_ int, req control.Request) []byte {
		seen = append(seen, req.ID)
		return okReply(req.ID)
	})
	for i := int64(1); i <= 3; i++ {
		rep, err := tr.RoundTrip(context.Background(), control.Request{Op: "query", What: "state"})
		require.NoError(t, err)
		assert.Equal(t, i, rep.ID)
	}
	assert.Equal(t, []int64{1, 2, 3}, seen)
}

func TestWrongIDIsProtocolErrorAndCloses(t *testing.T) {
	var calls atomic.Int32
	tr := pipeTransport(t, func(_ int, req control.Request) []byte {
		calls.Add(1)
		return okReply(req.ID + 41)
	})
	_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrProtocol)
	_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrClosed)
	assert.EqualValues(t, 1, calls.Load(), "nothing sent after the protocol error")
}

func TestMalformedReplyIsProtocolError(t *testing.T) {
	tr := pipeTransport(t, func(int, control.Request) []byte { return []byte("not json\n") })
	_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrProtocol)
}

func TestOversizeLineIsProtocolError(t *testing.T) {
	tr := pipeTransport(t, func(int, control.Request) []byte {
		return []byte(strings.Repeat("a", MaxLineBytes+10) + "\n")
	})
	_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrProtocol)
	_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrClosed)
}

func TestLineAtCapIsAccepted(t *testing.T) {
	tr := pipeTransport(t, func(_ int, req control.Request) []byte {
		prefix := `{"id":1,"ok":true,"detail":"`
		suffix := `"}`
		pad := MaxLineBytes - len(prefix) - len(suffix)
		return []byte(prefix + strings.Repeat("a", pad) + suffix + "\n")
	})
	rep, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	require.NoError(t, err)
	assert.True(t, rep.OK)
}

func TestRequestDeadline(t *testing.T) {
	near := func(got time.Time, want time.Duration) bool {
		d := time.Until(got) - want
		return d > -time.Second && d < time.Second
	}
	assert.True(t, near(requestDeadline(context.Background(), control.Request{}), 12*time.Second))
	assert.True(t, near(requestDeadline(context.Background(), control.Request{Timeout: "30s"}), 32*time.Second))
	assert.True(t, near(requestDeadline(context.Background(), control.Request{Timeout: "bogus"}), 12*time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	assert.True(t, near(requestDeadline(ctx, control.Request{Timeout: "1s"}), time.Minute))
}

// The real case behind the null-id rule: the server received id 8 with
// numeric pointer args, could not decode it, and answered with id null. The
// transport must hand that reply to the in-flight request and stay open.
func TestRecordedNullIDReplyAcceptedForInFlightRequest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "wire", "bad_request.jsonl"))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.GreaterOrEqual(t, len(lines), 4)

	for i := 0; i < len(lines); i += 2 { // both recordings in the file
		recordedReq, recordedRep := lines[i], lines[i+1]
		require.Contains(t, recordedRep, `"id":null`)
		t.Run(recordedReq, func(t *testing.T) {
			tr := pipeTransport(t, func(_ int, req control.Request) []byte {
				if req.ID == 1 {
					return []byte(recordedRep + "\n")
				}
				return okReply(req.ID)
			})
			rep, err := tr.RoundTrip(context.Background(), control.Request{Op: "inject"})
			require.NoError(t, err)
			assert.ErrorIs(t, rep.Err(), control.ErrBadRequest)
			assert.Zero(t, rep.ID)
			_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			require.NoError(t, err, "connection stays open")
		})
	}
}

func TestServerClosingIsTransportError(t *testing.T) {
	c, s := net.Pipe()
	tr := newTransport(c)
	go func() { _ = s.Close() }()
	_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.Error(t, err)
	assert.False(t, errors.Is(err, control.ErrProtocol))
}

func TestDialEndToEnd(t *testing.T) {
	srv := controltest.NewServer(t, "demo")
	srv.Handle(control.OpHello, func(control.Request) control.Reply {
		return control.Reply{OK: true, V: 1, Commands: []control.Command{{Name: "output-add", Kind: "admin"}}}
	})
	srv.Handle(control.OpQuery, func(control.Request) control.Reply {
		return control.Reply{OK: true, Done: control.Committed, State: control.State{Output: "HEADLESS-1"}}
	})
	c, err := Dial(context.Background(), "demo", control.WithRuntimeDir(srv.RuntimeDir()))
	require.NoError(t, err)
	defer c.Close()
	assert.Equal(t, 1, c.Hello().Version)
	st, err := c.State(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "HEADLESS-1", st.Output)
	_, err = c.Do(context.Background(), "output-add 1x1")
	assert.ErrorIs(t, err, control.ErrNotAllowed)
}

func TestDialMissingSession(t *testing.T) {
	_, err := Dial(context.Background(), "demo", control.WithRuntimeDir(t.TempDir()))
	assert.ErrorIs(t, err, control.ErrSessionNotFound)
}

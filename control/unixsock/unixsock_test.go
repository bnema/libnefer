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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
)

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
	calls := 0
	tr := pipeTransport(t, func(_ int, req control.Request) []byte {
		calls++
		return okReply(req.ID + 41)
	})
	_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrProtocol)
	_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrClosed)
	assert.Equal(t, 1, calls, "nothing sent after the protocol error")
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

func TestContextCancelUnblocksRead(t *testing.T) {
	tr := pipeTransport(t, func(int, control.Request) []byte { return nil }) // never answers
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	done := make(chan error, 1)
	go func() {
		_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
		done <- err
	}()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("RoundTrip did not return after cancel")
	}
	_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	assert.ErrorIs(t, err, control.ErrClosed)
}

func TestContextDeadlineBoundsRead(t *testing.T) {
	tr := pipeTransport(t, func(int, control.Request) []byte { return nil })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestCanceledContextSendsNothing(t *testing.T) {
	calls := 0
	tr := pipeTransport(t, func(_ int, req control.Request) []byte { calls++; return okReply(req.ID) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := tr.RoundTrip(ctx, control.Request{Op: "hello"})
	assert.ErrorIs(t, err, context.Canceled)
	_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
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

func TestNullIDBadRequestDecodes(t *testing.T) {
	tr := pipeTransport(t, func(int, control.Request) []byte {
		return []byte(`{"detail":"unknown injection kind","id":null,"ok":false,"done":"","diff":{},"state":{"output":"","window":null},"late":null,"error":"bad-request"}` + "\n")
	})
	rep, err := tr.RoundTrip(context.Background(), control.Request{Op: "inject", Kind: "bogus"})
	require.NoError(t, err)
	assert.ErrorIs(t, rep.Err(), control.ErrBadRequest)
	assert.Equal(t, "unknown injection kind", rep.Detail)
	// Stream is still in sync: the connection stays usable.
	_, err = tr.RoundTrip(context.Background(), control.Request{Op: "inject", Kind: "bogus"})
	require.NoError(t, err)
}

func TestNullOrAbsentIDBadRequestAcceptedForInFlightRequest(t *testing.T) {
	for name, line := range map[string]string{
		"null":   `{"id":null,"ok":false,"error":"bad-request"}`,
		"absent": `{"ok":false,"error":"bad-request","detail":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			tr := pipeTransport(t, func(_ int, req control.Request) []byte {
				if req.ID == 1 {
					return []byte(line + "\n")
				}
				return okReply(req.ID)
			})
			rep, err := tr.RoundTrip(context.Background(), control.Request{Op: "inject", ID: 7})
			require.NoError(t, err)
			assert.ErrorIs(t, rep.Err(), control.ErrBadRequest)
			_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			require.NoError(t, err, "connection stays open")
		})
	}
}

// The real case behind the rule: the server received id 8 with numeric
// pointer args, could not decode it, and answered with id null.
func TestRecordedNullIDReplyAcceptedForInFlightRequest(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "wire", "bad_request.jsonl"))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	require.GreaterOrEqual(t, len(lines), 2)
	recordedReq, recordedRep := lines[0], lines[1]
	require.Contains(t, recordedReq, `"id":8`)
	require.Contains(t, recordedRep, `"id":null`)

	tr := pipeTransport(t, func(_ int, req control.Request) []byte {
		if req.ID == 1 {
			return []byte(recordedRep + "\n")
		}
		return okReply(req.ID)
	})
	rep, err := tr.RoundTrip(context.Background(), control.Request{Op: "inject", ID: 8})
	require.NoError(t, err)
	assert.ErrorIs(t, rep.Err(), control.ErrBadRequest)
	_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
	require.NoError(t, err, "connection stays open")
}

func TestNullIDOtherRepliesAreProtocolErrors(t *testing.T) {
	for name, line := range map[string]string{
		"ok":            `{"id":null,"ok":true}`,
		"other error":   `{"id":null,"ok":false,"error":"busy"}`,
		"absent ok":     `{"ok":true}`,
		"explicit zero": `{"id":0,"ok":false,"error":"bad-request"}`,
		"wrong id":      `{"id":9,"ok":false,"error":"bad-request"}`,
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			tr := pipeTransport(t, func(int, control.Request) []byte { calls++; return []byte(line + "\n") })
			_, err := tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			assert.ErrorIs(t, err, control.ErrProtocol)
			_, err = tr.RoundTrip(context.Background(), control.Request{Op: "hello"})
			assert.ErrorIs(t, err, control.ErrClosed)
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

// socketRuntimeDir starts a unix socket server for session "demo" under a
// short runtime dir (unix socket paths are length-limited).
func socketRuntimeDir(t *testing.T, script func(n int, req control.Request) []byte) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "u")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	p := control.SocketPath(dir, "demo")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	ln, err := net.Listen("unix", p)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			serve(t, conn, script)
		}
	}()
	return dir
}

func TestDialEndToEnd(t *testing.T) {
	dir := socketRuntimeDir(t, func(_ int, req control.Request) []byte {
		switch req.Op {
		case control.OpHello:
			b, _ := json.Marshal(map[string]any{"id": req.ID, "ok": true, "v": 1,
				"commands": []map[string]any{{"name": "output-add", "kind": "admin"}}})
			return append(b, '\n')
		case control.OpQuery:
			return []byte(`{"id":` + itoa(req.ID) + `,"ok":true,"done":"committed","state":{"output":"HEADLESS-1","window":null}}` + "\n")
		}
		return nil
	})
	c, err := Dial(context.Background(), "demo", control.WithRuntimeDir(dir))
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

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

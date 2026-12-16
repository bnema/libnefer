package controltest_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
	"bnema.dev/libnefer/control/controltest"
	"bnema.dev/libnefer/control/unixsock"
)

func TestStreamScriptFixtures(t *testing.T) {
	want := map[string]int{
		"gaps": 1, "locked": 1, "reconnect": 4, "end": 2,
		"protocol": 4, "protocol-loop": 12, "flaky": 1, "forbidden": 1,
	}
	for name, n := range want {
		conns, err := controltest.ReadStreamScript(filepath.Join("..", "testdata", "stream", name+".jsonl"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(conns) != n {
			t.Errorf("%s: %d connections, want %d", name, len(conns), n)
		}
	}
}

func TestStreamScriptReconnectShape(t *testing.T) {
	conns, err := controltest.ReadStreamScript(filepath.Join("..", "testdata", "stream", "reconnect.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var rep struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(conns[1].Reply, &rep); err != nil || rep.OK || rep.Error != "busy" {
		t.Fatalf("reply = %s (%v)", conns[1].Reply, err)
	}
	if conns[1].End != controltest.StreamDrop || len(conns[1].Lines) != 0 {
		t.Fatalf("conn 2 = %+v", conns[1])
	}
	if len(conns[0].Lines) != 2 || conns[3].End != controltest.StreamHold {
		t.Fatalf("conns = %+v", conns)
	}
}

func TestStreamScriptErrors(t *testing.T) {
	cases := map[string]string{
		"json before connect": "{\"id\":1,\"ok\":true}\n",
		"no terminator":       "# connect\n{\"id\":1,\"ok\":true}\n",
		"connect then drop":   "# connect\n# drop\n",
		"nested connect":      "# connect\n{\"id\":1,\"ok\":true}\n# connect\n",
		"stray terminator":    "# hold\n",
	}
	for name, body := range cases {
		p := filepath.Join(t.TempDir(), "s.jsonl")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := controltest.ReadStreamScript(p); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	p := filepath.Join(t.TempDir(), "ok.jsonl")
	body := "# comment\n\n# connect\n{\"id\":1,\"ok\":true}\n# a note\n{\"event\":\"locked\"}\n# hold\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	conns, err := controltest.ReadStreamScript(p)
	if err != nil || len(conns) != 1 || len(conns[0].Lines) != 1 || !strings.Contains(string(conns[0].Lines[0]), "locked") {
		t.Fatalf("%+v, %v", conns, err)
	}
}

func replayServer(t *testing.T, files ...string) *controltest.Server {
	t.Helper()
	s := controltest.NewServer(t, "demo")
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = filepath.Join("..", "testdata", "stream", f)
	}
	s.ReplayStream(paths...)
	return s
}

func dialStream(t *testing.T, s *controltest.Server) (control.Stream, error) {
	t.Helper()
	return unixsock.Dialer{}.DialStream(ctxTimeout(t), s.SocketPath())
}

func ctxTimeout(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestStreamReplayGapsByteForByte(t *testing.T) {
	s := replayServer(t, "gaps.jsonl")
	conns, err := controltest.ReadStreamScript(filepath.Join("..", "testdata", "stream", "gaps.jsonl"))
	require.NoError(t, err)

	conn, err := net.Dial("unix", s.SocketPath())
	require.NoError(t, err)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	_, err = conn.Write([]byte(`{"id":1,"op":"subscribe"}` + "\n"))
	require.NoError(t, err)
	r := bufio.NewReader(conn)

	got, err := r.ReadString('\n')
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":1,"ok":true}`, got)
	for i, want := range conns[0].Lines {
		got, err := r.ReadString('\n')
		require.NoError(t, err, "line %d", i)
		var compact bytes.Buffer
		require.NoError(t, json.Compact(&compact, want))
		assert.Equal(t, compact.String()+"\n", got, "line %d", i)
	}
	assert.Equal(t, [][]byte{[]byte(`{"id":1,"op":"subscribe"}`)}, s.RawRequests())
}

func TestStreamReplayRefusalKeepsRequestMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "busy.jsonl")
	body := "# connect\n{\"id\":1,\"ok\":false,\"done\":\"\",\"diff\":{},\"late\":null,\"error\":\"busy\"}\n# hold\n"
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	s := controltest.NewServer(t, "demo")
	s.ReplayStream(p)

	conn, err := net.Dial("unix", s.SocketPath())
	require.NoError(t, err)
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(conn)
	_, err = conn.Write([]byte(`{"id":1,"op":"subscribe"}` + "\n"))
	require.NoError(t, err)
	l, err := r.ReadString('\n')
	require.NoError(t, err)
	assert.Contains(t, l, `"error":"busy"`)
	_, err = conn.Write([]byte(`{"id":2,"op":"hello"}` + "\n"))
	require.NoError(t, err)
	l, err = r.ReadString('\n')
	require.NoError(t, err)
	var rep control.Reply
	require.NoError(t, json.Unmarshal([]byte(l), &rep))
	assert.EqualValues(t, 2, rep.ID)
	assert.True(t, rep.OK)
}

func TestStreamReplayReconnectBusyAndExhausted(t *testing.T) {
	s := replayServer(t, "reconnect.jsonl")
	st, err := dialStream(t, s)
	require.NoError(t, err)
	st.Close()
	_, err = dialStream(t, s)
	assert.ErrorIs(t, err, control.ErrBusy) // connection 2 of the script
	for range 2 {
		st, err = dialStream(t, s)
		require.NoError(t, err)
		st.Close()
	}
	_, err = dialStream(t, s) // scripts used up
	assert.ErrorIs(t, err, control.ErrBusy)
}

func TestStreamReplayWithoutScriptsIsBadRequest(t *testing.T) {
	s := controltest.NewServer(t, "demo")
	_, err := dialStream(t, s)
	assert.ErrorIs(t, err, control.ErrBadRequest)
}

func TestStreamReplayServerCloseEndsHeldStream(t *testing.T) {
	s := replayServer(t, "locked.jsonl")
	st, err := dialStream(t, s)
	require.NoError(t, err)
	defer st.Close()
	var line control.EventLine
	for range 5 { // every scripted line
		require.NoError(t, st.Next(ctxTimeout(t), &line))
	}
	s.Close()
	err = st.Next(ctxTimeout(t), &line)
	require.Error(t, err)
	assert.NotErrorIs(t, err, context.DeadlineExceeded)
	assert.NotErrorIs(t, err, control.ErrClosed)
}

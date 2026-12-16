package unixsock

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/control"
)

const (
	okAck     = `{"id":1,"ok":true}` + "\n"
	resetLine = `{"event":"state","rev":3,"reset":true,"state":{"output":"H","windows":[],"x":1}}` + "\n"
)

// streamPeer is the server end of a net.Pipe: it reads the subscribe request,
// answers with ack, and leaves the connection to the test.
type streamPeer struct {
	conn net.Conn
	req  chan string
}

func newStreamPeer(t *testing.T, ack string) (net.Conn, *streamPeer) {
	t.Helper()
	c, s := net.Pipe()
	p := &streamPeer{conn: s, req: make(chan string, 1)}
	go func() {
		line, err := bufio.NewReader(s).ReadString('\n')
		if err != nil {
			close(p.req)
			return
		}
		p.req <- line
		if ack != "" {
			_, _ = s.Write([]byte(ack))
		}
	}()
	t.Cleanup(func() { _ = c.Close(); _ = s.Close() })
	return c, p
}

// open completes a handshake against an ok ack.
func open(t *testing.T, ctx context.Context) (*stream, *streamPeer) {
	t.Helper()
	c, p := newStreamPeer(t, okAck)
	st, err := handshake(ctx, c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st, p
}

func TestDialStreamAckOK(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, p := open(t, context.Background())
		assert.Equal(t, `{"id":1,"op":"subscribe"}`+"\n", <-p.req)
		go func() { _, _ = p.conn.Write([]byte(resetLine)) }()
		var l control.EventLine
		require.NoError(t, st.Next(context.Background(), &l))
		assert.Equal(t, "state", l.Event)
		assert.True(t, l.Reset)
		assert.EqualValues(t, 3, l.Rev)
		assert.Equal(t, `{"output":"H","windows":[],"x":1}`, string(l.State))
	})
}

func TestDialStreamRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for name, tc := range map[string]struct {
			ack  string
			want error
		}{
			"busy":      {`{"id":1,"ok":false,"error":"busy"}`, control.ErrBusy},
			"forbidden": {`{"id":1,"ok":false,"error":"forbidden"}`, control.ErrForbidden},
			"bad-req":   {`{"id":null,"ok":false,"error":"bad-request"}`, control.ErrBadRequest},
			"other id":  {`{"id":2,"ok":true}`, control.ErrProtocol},
			"ok string": {`{"id":1,"ok":"yes"}`, control.ErrProtocol},
			"ok+error":  {`{"id":1,"ok":true,"error":"x"}`, control.ErrProtocol},
			"garbage":   {`not json`, control.ErrProtocol},
		} {
			c, p := newStreamPeer(t, tc.ack+"\n")
			_, err := handshake(context.Background(), c)
			assert.ErrorIs(t, err, tc.want, name)
			<-p.req
			_, rerr := p.conn.Read(make([]byte, 1))
			assert.ErrorIs(t, rerr, io.EOF, "%s: connection closed", name)
		}
	})
}

func TestDialStreamSilentPeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newStreamPeer(t, "")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		start := time.Now()
		_, err := handshake(ctx, c)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 3*time.Second, time.Since(start))
	})
}

func TestStreamPartialLineSurvivesCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, p := open(t, context.Background())
		<-p.req
		half := resetLine[:20]
		go func() { _, _ = p.conn.Write([]byte(half)) }()
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Second, cancel)
		var l control.EventLine
		err := st.Next(ctx, &l)
		assert.Equal(t, context.Canceled, err)

		go func() { _, _ = p.conn.Write([]byte(resetLine[20:])) }()
		require.NoError(t, st.Next(context.Background(), &l))
		assert.EqualValues(t, 3, l.Rev)
	})
}

func TestStreamCloseInterruptsNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, _ := open(t, context.Background())
		time.AfterFunc(time.Second, func() { _ = st.Close() })
		var l control.EventLine
		assert.ErrorIs(t, st.Next(context.Background(), &l), control.ErrClosed)
		assert.ErrorIs(t, st.Next(context.Background(), &l), control.ErrClosed)
		assert.NoError(t, st.Close())
	})
}

func TestStreamPeerClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, p := open(t, context.Background())
		<-p.req
		_ = p.conn.Close()
		var l control.EventLine
		err := st.Next(context.Background(), &l)
		require.Error(t, err)
		assert.NotErrorIs(t, err, control.ErrClosed)
		assert.NotErrorIs(t, err, context.Canceled)
		assert.ErrorIs(t, st.Next(context.Background(), &l), control.ErrClosed)
	})
}

func TestStreamProtocolErrors(t *testing.T) {
	for name, line := range map[string]string{
		"oversize":  strings.Repeat("a", MaxLineBytes+1) + "\n",
		"no event":  `{"rev":1}` + "\n",
		"not obj":   `[1]` + "\n",
		"not json":  "nope\n",
		"event num": `{"event":1}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st, p := open(t, context.Background())
				<-p.req
				go func() { _, _ = p.conn.Write([]byte(line)) }()
				var l control.EventLine
				assert.ErrorIs(t, st.Next(context.Background(), &l), control.ErrProtocol)
				assert.ErrorIs(t, st.Next(context.Background(), &l), control.ErrClosed)
			})
		})
	}
}

func TestStreamUnknownFieldsAndEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, p := open(t, context.Background())
		<-p.req
		go func() {
			_, _ = p.conn.Write([]byte(`{"event":"hint","rev":99,"extra":{"a":[1,2]}}` + "\n"))
			_, _ = p.conn.Write([]byte(`{"event":"state","rev":4,"prev":3,"changed":["x"],"future":true,"state":{}}` + "\n"))
		}()
		var l control.EventLine
		require.NoError(t, st.Next(context.Background(), &l))
		assert.Equal(t, "hint", l.Event)
		require.NoError(t, st.Next(context.Background(), &l))
		assert.Equal(t, control.ChangeOther, l.Changed)
	})
}

func eventLine(windows int) []byte {
	var b strings.Builder
	b.WriteString(`{"event":"state","rev":9,"prev":8,"changed":["window"],"state":{"output":"H","windows":[`)
	for i := range windows {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"app_id":"foot","marks":["a","b"]}`, i)
	}
	b.WriteString(`]}}`)
	return []byte(b.String())
}

func TestDecodeEventLineAllocations(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector changes allocation counts")
	}
	var got [2]float64
	for i, n := range []int{1, 200} {
		raw := eventLine(n)
		var l control.EventLine
		require.NoError(t, decodeEventLine(raw, &l)) // warm-up
		got[i] = testing.AllocsPerRun(100, func() { _ = decodeEventLine(raw, &l) })
		t.Logf("decodeEventLine, %d windows (%d bytes): %v allocs", n, len(raw), got[i])
		assert.LessOrEqual(t, got[i], float64(2))
	}
	assert.Equal(t, got[0], got[1], "allocations must not depend on the state size")
}

func TestLineReaderAllocations(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector changes allocation counts")
	}
	var in []byte
	for i := range 10 {
		in = append(in, eventLine(i+1)...)
		in = append(in, '\n')
	}
	br := bytes.NewReader(in)
	r := bufio.NewReaderSize(br, 1<<10) // smaller than the longest line
	lr := lineReader{r: r}
	run := func() {
		br.Reset(in)
		r.Reset(br)
		for range 10 {
			if _, err := lr.read(); err != nil {
				panic(err)
			}
		}
	}
	run() // warm-up grows buf
	n := testing.AllocsPerRun(100, run)
	t.Logf("lineReader.read, 10 lines: %v allocs", n)
	assert.Zero(t, n)
}

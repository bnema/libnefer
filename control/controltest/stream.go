package controltest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
)

// StreamEnd says how a scripted stream connection ends.
type StreamEnd uint8

// Stream connection terminators.
const (
	// StreamDrop closes the connection after the scripted lines.
	StreamDrop StreamEnd = iota + 1
	// StreamHold keeps a successful connection open, or returns a refused one
	// to request mode.
	StreamHold
)

// StreamConn is one scripted subscription connection.
type StreamConn struct {
	Reply []byte   // the reply to the subscribe request
	Lines [][]byte // event lines, in order
	End   StreamEnd
}

// ReadStreamScript parses a stream fixture; see testdata/stream/README.
func ReadStreamScript(path string) ([]StreamConn, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var (
		conns []StreamConn
		cur   *StreamConn
		n     int
	)
	fail := func(format string, a ...any) ([]StreamConn, error) {
		return nil, fmt.Errorf("%s:%d: %s", path, n, fmt.Sprintf(format, a...))
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		n++
		line := bytes.TrimSpace(sc.Bytes())
		switch {
		case len(line) == 0:
		case string(line) == "# connect":
			if cur != nil {
				return fail("# connect inside an open connection")
			}
			cur = &StreamConn{}
		case string(line) == "# drop" || string(line) == "# hold":
			if cur == nil {
				return fail("terminator outside a connection")
			}
			if cur.Reply == nil {
				return fail("terminator before the reply line")
			}
			cur.End = StreamDrop
			if line[2] == 'h' {
				cur.End = StreamHold
			}
			conns = append(conns, *cur)
			cur = nil
		case line[0] == '#':
		default:
			if cur == nil {
				return fail("JSON line outside a connection")
			}
			if !json.Valid(line) {
				return fail("invalid JSON")
			}
			b := bytes.Clone(line)
			if cur.Reply == nil {
				cur.Reply = b
			} else {
				cur.Lines = append(cur.Lines, b)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if cur != nil {
		return fail("end of file with a connection open")
	}
	return conns, nil
}

// busyReply is the answer once the scripted connections are used up.
var busyReply = []byte(`{"id":1,"ok":false,"done":"","diff":{},"late":null,"error":"busy"}`)

// ReplayStream loads stream scripts (see ReadStreamScript) and serves the
// n-th subscribe request with the n-th connection of the scripts, in load
// order. A failed scripted reply leaves the connection in request mode. Once
// the scripts are used up, subscribe gets busy. A script that cannot be read
// fails the test.
func (s *Server) ReplayStream(paths ...string) {
	s.t.Helper()
	var all []StreamConn
	for _, p := range paths {
		conns, err := ReadStreamScript(p)
		if err != nil {
			s.t.Fatalf("controltest: %v", err)
		}
		all = append(all, conns...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streams = append(s.streams, all...)
}

func (s *Server) hasStreams() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.streams) > 0
}

// serveStream answers one subscribe request with the next scripted
// connection. It reports whether the connection stays in request mode.
func (s *Server) serveStream(conn net.Conn, r *bufio.Reader, in incoming) bool {
	s.mu.Lock()
	var sc StreamConn
	exhausted := s.streamNext >= len(s.streams)
	if !exhausted {
		sc = s.streams[s.streamNext]
		s.streamNext++
	}
	s.mu.Unlock()
	if exhausted {
		return s.write(conn, withID(busyReply, in.req.ID, true))
	}
	if !s.write(conn, withID(sc.Reply, in.req.ID, true)) {
		return false
	}
	var rep struct {
		OK bool `json:"ok"`
	}
	_ = json.Unmarshal(sc.Reply, &rep)
	if !rep.OK {
		return sc.End == StreamHold // hold: back to request mode
	}
	for _, l := range sc.Lines {
		if !s.write(conn, l) {
			return false
		}
	}
	if sc.End == StreamHold {
		// Discard input until the peer or the server closes the connection.
		for {
			if _, err := r.ReadByte(); err != nil {
				return false
			}
		}
	}
	return false
}

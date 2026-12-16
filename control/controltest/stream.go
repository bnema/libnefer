package controltest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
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

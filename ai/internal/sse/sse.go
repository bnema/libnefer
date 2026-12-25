// Package sse is the private Server-Sent Events plumbing shared by the chat
// adapters: event framing and lossless, context-aware event delivery. It also
// holds the HTTP client and error rules of every request with credentials.
//
// Framing is derived from packages/provider/sse.go of zut
// (github.com/bnema/zut), MIT License, Copyright (c) 2026 Patric Eckhart.
// See ../../NOTICE for the full license text.
package sse

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
)

// MaxEventSize caps the bytes buffered for one event.
const MaxEventSize = 16 << 20

// ErrEventTooLarge reports an event over the size cap.
var ErrEventTooLarge = errors.New("sse: event too large")

// Event is one dispatched server-sent event.
type Event struct {
	Name string // the event: field, empty when absent
	Data string // data: lines joined by \n
}

// Read parses r and calls fn for each complete event until fn returns false,
// EOF or an error. LF and CRLF line ends and comment lines are handled. An
// event is dispatched when its blank line arrives and it carried at least one
// data field. An unterminated event at EOF is discarded, so a truncated stream
// never yields a half event: callers see the missing terminal event instead.
// Read returns nil at EOF.
func Read(r io.Reader, fn func(Event) bool) error {
	return ReadLimit(r, MaxEventSize, fn)
}

// ReadLimit is Read with an explicit per-event size cap.
func ReadLimit(r io.Reader, limit int, fn func(Event) bool) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var (
		name, data strings.Builder
		hasData    bool
		size       int
		line       []byte
	)
	reset := func() {
		name.Reset()
		data.Reset()
		hasData = false
		size = 0
	}
	for {
		var err error
		line, err = readLine(br, line[:0], limit-size)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		size += len(line) + 1
		if len(line) == 0 {
			if hasData {
				ev := Event{Name: name.String(), Data: data.String()}
				reset()
				if !fn(ev) {
					return nil
				}
			} else {
				reset()
			}
			continue
		}
		if line[0] == ':' {
			continue
		}
		field, value, _ := bytes.Cut(line, []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(field) {
		case "event":
			name.Reset()
			name.Write(value)
		case "data":
			if hasData {
				data.WriteByte('\n')
			}
			data.Write(value)
			hasData = true
		}
	}
}

// readLine reads one terminated line without its \n or \r\n. A final line
// without a terminator is reported as io.EOF and discarded. limit bounds the
// line length.
func readLine(br *bufio.Reader, buf []byte, limit int) ([]byte, error) {
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > limit {
			return nil, ErrEventTooLarge
		}
		switch err {
		case nil:
			buf = buf[:len(buf)-1]
			if n := len(buf); n > 0 && buf[n-1] == '\r' {
				buf = buf[:n-1]
			}
			return buf, nil
		case bufio.ErrBufferFull:
		default:
			return nil, err
		}
	}
}

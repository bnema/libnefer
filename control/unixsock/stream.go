package unixsock

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"bnema.dev/libnefer/control"
)

const streamReadBuf = 16 << 10

// Subscribe opens the state stream of the session id over its unix control
// socket.
func Subscribe(ctx context.Context, id string, opts ...control.Option) (*control.Subscription, error) {
	return control.Subscribe(ctx, Dialer{}, id, opts...)
}

// DialStream connects to the socket at socketPath, sends subscribe and reads
// the acknowledgement.
func (Dialer) DialStream(ctx context.Context, socketPath string) (control.Stream, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, err
	}
	st, err := handshake(ctx, conn)
	if err != nil {
		return nil, err
	}
	return st, nil
}

// handshake sends subscribe on conn and validates the ack. On any error it
// closes conn.
func handshake(ctx context.Context, conn net.Conn) (*stream, error) {
	err := conn.SetDeadline(requestDeadline(ctx, control.Request{}))
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("neferwl: set deadline: %w", err)
	}
	fired := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(fired)
		_ = conn.SetDeadline(time.Now())
	})
	lr := lineReader{r: bufio.NewReaderSize(conn, streamReadBuf)}
	rep, err := ack(conn, &lr)
	if !stop() {
		<-fired
	}
	if err == nil && !rep.OK {
		_ = conn.Close()
		return nil, rep.Err()
	}
	if err != nil {
		_ = conn.Close()
		cerr := ctx.Err()
		if cerr == nil && errors.Is(err, os.ErrDeadlineExceeded) {
			if _, ok := ctx.Deadline(); ok {
				cerr = context.DeadlineExceeded
			}
		}
		if cerr != nil && !errors.Is(err, control.ErrProtocol) {
			return nil, fmt.Errorf("%w: %v", cerr, err)
		}
		return nil, err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("neferwl: clear deadline: %w", err)
	}
	return newStream(conn, lr), nil
}

// ack sends the subscribe request and returns the validated reply.
func ack(conn net.Conn, lr *lineReader) (control.Reply, error) {
	line, err := control.EncodeRequestLine(control.Request{ID: 1, Op: control.OpSubscribe})
	if err != nil {
		return control.Reply{}, err
	}
	if _, err := conn.Write(line); err != nil {
		return control.Reply{}, fmt.Errorf("neferwl: write: %w", err)
	}
	raw, err := lr.read()
	if err != nil {
		return control.Reply{}, err
	}
	return parseReply(raw, 1)
}

// lineReader reads newline-terminated lines of at most MaxLineBytes into a
// buffer that is kept across calls: after a read error, the partial line is
// resumed by the next call.
type lineReader struct {
	r     *bufio.Reader
	buf   []byte
	ready bool // buf holds a line already returned
}

// read returns the next line without its terminator. The result is valid
// until the next call.
func (l *lineReader) read() ([]byte, error) {
	if l.ready {
		l.buf, l.ready = l.buf[:0], false
	}
	for {
		chunk, err := l.r.ReadSlice('\n')
		l.buf = append(l.buf, chunk...)
		if len(bytes.TrimRight(l.buf, "\r\n")) > MaxLineBytes {
			return nil, fmt.Errorf("%w: line exceeds %d bytes", control.ErrProtocol, MaxLineBytes)
		}
		switch {
		case err == nil:
			l.ready = true
			return bytes.TrimRight(l.buf, "\r\n"), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return nil, fmt.Errorf("neferwl: read: %w", err)
		}
	}
}

// decodeEventLine decodes raw into line, reusing the capacity of line.State.
func decodeEventLine(raw []byte, line *control.EventLine) error {
	*line = control.EventLine{State: line.State[:0]}
	if err := json.Unmarshal(raw, line); err != nil {
		return fmt.Errorf("%w: event line: %v", control.ErrProtocol, err)
	}
	if line.Event == "" {
		return fmt.Errorf("%w: event line has no event", control.ErrProtocol)
	}
	return nil
}

// stream implements control.Stream. Next is called from one goroutine at a
// time; Close from any.
type stream struct {
	conn net.Conn
	lr   lineReader

	expire func()        // context.AfterFunc callback, built once
	fired  chan struct{} // signals the end of expire; capacity 1

	done         chan struct{}
	once         sync.Once
	cerr         error
	callerClosed atomic.Bool
}

func newStream(conn net.Conn, lr lineReader) *stream {
	s := &stream{conn: conn, lr: lr, fired: make(chan struct{}, 1), done: make(chan struct{})}
	s.expire = func() {
		if err := s.conn.SetReadDeadline(time.Now()); err != nil {
			s.shutdown()
		}
		s.fired <- struct{}{}
	}
	return s
}

func (s *stream) isClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Next decodes the next event line into line.
func (s *stream) Next(ctx context.Context, line *control.EventLine) error {
	if s.isClosed() {
		return control.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var stop func() bool
	if ctx.Done() != nil {
		stop = context.AfterFunc(ctx, s.expire)
	}
	raw, err := s.lr.read()
	cbRan := false
	if stop != nil && !stop() {
		<-s.fired
		cbRan = true
	}
	if cbRan && !s.isClosed() {
		// The callback is finished, so clearing its deadline is safe.
		if derr := s.conn.SetReadDeadline(time.Time{}); derr != nil {
			s.shutdown()
		}
	}
	if err == nil {
		err = decodeEventLine(raw, line)
		if err == nil {
			return nil
		}
	}
	if errors.Is(err, os.ErrDeadlineExceeded) && ctx.Err() != nil && !s.isClosed() {
		return ctx.Err() // the partial line is kept in s.lr
	}
	s.shutdown()
	if s.callerClosed.Load() {
		return control.ErrClosed
	}
	return err
}

// Close closes the connection and interrupts a Next in progress. It takes no
// lock, never waits and is idempotent.
func (s *stream) Close() error {
	s.callerClosed.Store(true)
	s.shutdown()
	return s.cerr
}

func (s *stream) shutdown() {
	s.once.Do(func() {
		close(s.done)
		s.cerr = s.conn.Close()
	})
}

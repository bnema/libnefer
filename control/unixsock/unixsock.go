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

const (
	// MaxLineBytes caps one reply line.
	MaxLineBytes = 1 << 20

	defaultDeadline = 12 * time.Second
	deadlineSlack   = 2 * time.Second
)

// Dial connects to the session id over its unix control socket.
func Dial(ctx context.Context, id string, opts ...control.Option) (*control.Client, error) {
	return control.Dial(ctx, Dialer{}, id, opts...)
}

// Dialer implements control.Dialer for unix sockets.
type Dialer struct{}

// Dial connects to the socket at socketPath.
func (Dialer) Dial(ctx context.Context, socketPath string) (control.Transport, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, err
	}
	return newTransport(conn), nil
}

// transport sends one request at a time and reads its reply line. After any
// error it closes the connection and refuses further requests.
//
// Turns are handed out through sem, a channel, so a queued RoundTrip can give
// up when its context ends. Close takes no lock: it closes done and the
// connection, which interrupts I/O in progress.
type transport struct {
	conn net.Conn
	r    *bufio.Reader

	sem  chan struct{} // holds the turn; also guards nextID and r
	done chan struct{} // closed by Close
	once sync.Once
	cerr error

	callerClosed atomic.Bool // Close was called, as opposed to an I/O failure

	nextID int64
}

func newTransport(conn net.Conn) *transport {
	return &transport{
		conn: conn, r: bufio.NewReaderSize(conn, 64<<10),
		sem: make(chan struct{}, 1), done: make(chan struct{}),
	}
}

func requestDeadline(ctx context.Context, req control.Request) time.Time {
	if dl, ok := ctx.Deadline(); ok {
		return dl
	}
	if req.Timeout != "" {
		if d, err := time.ParseDuration(req.Timeout); err == nil && d > 0 {
			return time.Now().Add(d + deadlineSlack)
		}
	}
	return time.Now().Add(defaultDeadline)
}

func (t *transport) isClosed() bool {
	select {
	case <-t.done:
		return true
	default:
		return false
	}
}

// acquire waits for a turn. It returns ctx.Err() or ErrClosed without having
// touched the connection.
func (t *transport) acquire(ctx context.Context) error {
	if t.isClosed() {
		return control.ErrClosed
	}
	select {
	case t.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
		return control.ErrClosed
	}
	if t.isClosed() {
		<-t.sem
		return control.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		<-t.sem
		return err
	}
	return nil
}

// RoundTrip assigns the next request ID, writes the request and reads the
// reply. A reply with another ID is control.ErrProtocol, except a bad-request
// failure with a null or absent ID, which is returned as is.
//
// A context that ends before the request is written (while queued, or while
// the first byte is still blocked) returns its error and leaves the transport
// usable. Once the request is written, any failure
// closes the transport, except that a complete reply already read wins over
// a simultaneous cancellation.
func (t *transport) RoundTrip(ctx context.Context, req control.Request) (control.Reply, error) {
	if err := t.acquire(ctx); err != nil {
		return control.Reply{}, err
	}
	defer func() { <-t.sem }()

	t.nextID++
	req.ID = t.nextID
	line, err := control.EncodeRequestLine(req)
	if err != nil {
		return control.Reply{}, err // nothing written; transport still usable
	}

	if err := t.conn.SetDeadline(requestDeadline(ctx, req)); err != nil {
		t.shutdown()
		return control.Reply{}, fmt.Errorf("neferwl: set deadline: %w", err)
	}
	// The callback must be finished before this call releases its turn, or
	// it could shorten the next request's deadline.
	fired := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(fired)
		if err := t.conn.SetDeadline(time.Now()); err != nil {
			t.shutdown()
		}
	})
	rep, n, err := t.exchange(line, req.ID)
	if !stop() {
		<-fired
	}
	if err == nil {
		return rep, nil
	}
	if n == 0 && ctx.Err() != nil && errors.Is(err, os.ErrDeadlineExceeded) && !t.isClosed() {
		// Cancelled before any byte was written: the stream is intact.
		// The callback is finished, so clearing its deadline is safe.
		if derr := t.conn.SetDeadline(time.Time{}); derr == nil {
			return control.Reply{}, ctx.Err()
		}
	}
	t.shutdown()
	if t.callerClosed.Load() {
		return control.Reply{}, control.ErrClosed
	}
	if errors.Is(err, control.ErrProtocol) {
		return control.Reply{}, err
	}
	cerr := ctx.Err()
	if cerr == nil && errors.Is(err, os.ErrDeadlineExceeded) {
		if _, ok := ctx.Deadline(); ok {
			cerr = context.DeadlineExceeded // the socket deadline fired first
		}
	}
	if cerr != nil {
		return control.Reply{}, fmt.Errorf("%w: %v", cerr, err)
	}
	return control.Reply{}, err
}

// envelope is the presence-aware view of a reply line.
type envelope struct {
	ID    json.RawMessage `json:"id"`
	OK    *bool           `json:"ok"`
	Error *string         `json:"error"`
}

// exchange writes line and reads the reply. It also returns the number of
// bytes written, so the caller can tell a failed write that sent nothing.
func (t *transport) exchange(line []byte, id int64) (control.Reply, int, error) {
	n, err := t.conn.Write(line)
	if err != nil {
		return control.Reply{}, n, fmt.Errorf("neferwl: write: %w", err)
	}
	rep, err := t.readReply(id)
	return rep, n, err
}

func (t *transport) readReply(id int64) (control.Reply, error) {
	raw, err := t.readLine()
	if err != nil {
		return control.Reply{}, err
	}
	return parseReply(raw, id)
}

// parseReply validates one reply line against the request id.
func parseReply(raw []byte, id int64) (control.Reply, error) {
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return control.Reply{}, fmt.Errorf("%w: malformed reply: %v", control.ErrProtocol, err)
	}
	var rep control.Reply
	if err := json.Unmarshal(raw, &rep); err != nil {
		return control.Reply{}, fmt.Errorf("%w: malformed reply: %v", control.ErrProtocol, err)
	}
	if env.OK == nil {
		return control.Reply{}, fmt.Errorf("%w: reply has no boolean ok", control.ErrProtocol)
	}
	code := ""
	if env.Error != nil {
		code = *env.Error
	}
	switch {
	case *env.OK && code != "":
		return control.Reply{}, fmt.Errorf("%w: successful reply carries error %q", control.ErrProtocol, code)
	case !*env.OK && code == "":
		return control.Reply{}, fmt.Errorf("%w: failed reply has no error code", control.ErrProtocol)
	}
	// The server answers a request it cannot decode with a null (or absent)
	// id, even when the request carried one. Only that explicit bad-request
	// failure is accepted as the reply to the in-flight request; an explicit
	// id of 0 is a mismatch like any other.
	idNull := len(env.ID) == 0 || string(env.ID) == "null"
	switch {
	case idNull && !*env.OK && code == "bad-request":
		rep.ID = 0
	case idNull:
		return control.Reply{}, fmt.Errorf("%w: reply without id", control.ErrProtocol)
	case rep.ID != id:
		return control.Reply{}, fmt.Errorf("%w: reply id %d, want %d", control.ErrProtocol, rep.ID, id)
	}
	return rep, nil
}

// readLine reads one newline-terminated line of at most MaxLineBytes.
func (t *transport) readLine() ([]byte, error) {
	var buf []byte
	for {
		chunk, err := t.r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(bytes.TrimRight(buf, "\n")) > MaxLineBytes {
			return nil, fmt.Errorf("%w: reply line exceeds %d bytes", control.ErrProtocol, MaxLineBytes)
		}
		switch {
		case err == nil:
			return bytes.TrimRight(buf, "\r\n"), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return nil, fmt.Errorf("neferwl: read: %w", err)
		}
	}
}

// Close closes the connection and interrupts any I/O in progress. It takes no
// lock, never waits for a RoundTrip, and is idempotent.
func (t *transport) Close() error {
	t.callerClosed.Store(true) // before the connection closes, so an interrupted exchange sees it
	t.shutdown()
	return t.cerr
}

// shutdown closes the connection once. It is the only place that does.
func (t *transport) shutdown() {
	t.once.Do(func() {
		close(t.done)
		t.cerr = t.conn.Close()
	})
}

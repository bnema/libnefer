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
type transport struct {
	mu     sync.Mutex
	conn   net.Conn
	r      *bufio.Reader
	nextID int64
	closed bool
}

func newTransport(conn net.Conn) *transport {
	return &transport{conn: conn, r: bufio.NewReaderSize(conn, 64<<10)}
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

// RoundTrip assigns the next request ID, writes the request and reads the
// reply. A reply with another ID is control.ErrProtocol, except a bad-request
// failure with a null or absent ID, which is returned as is.
func (t *transport) RoundTrip(ctx context.Context, req control.Request) (control.Reply, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return control.Reply{}, control.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return control.Reply{}, err // nothing written; connection still usable
	}
	t.nextID++
	req.ID = t.nextID
	line, err := json.Marshal(req)
	if err != nil {
		return control.Reply{}, fmt.Errorf("%w: encode request: %v", control.ErrProtocol, err)
	}
	line = append(line, '\n')

	_ = t.conn.SetDeadline(requestDeadline(ctx, req))
	stop := context.AfterFunc(ctx, func() { _ = t.conn.SetDeadline(time.Now()) })
	defer stop()

	rep, err := t.exchange(line, req.ID)
	if err != nil {
		_ = t.closeLocked()
		cerr := ctx.Err()
		if cerr == nil && errors.Is(err, os.ErrDeadlineExceeded) {
			// The socket deadline can fire just before the context notices.
			if _, ok := ctx.Deadline(); ok {
				cerr = context.DeadlineExceeded
			}
		}
		if cerr != nil {
			return control.Reply{}, fmt.Errorf("%w: %v", cerr, err)
		}
		return control.Reply{}, err
	}
	return rep, nil
}

func (t *transport) exchange(line []byte, id int64) (control.Reply, error) {
	if _, err := t.conn.Write(line); err != nil {
		return control.Reply{}, fmt.Errorf("neferwl: write: %w", err)
	}
	raw, err := t.readLine()
	if err != nil {
		return control.Reply{}, err
	}
	var rep control.Reply
	if err := json.Unmarshal(raw, &rep); err != nil {
		return control.Reply{}, fmt.Errorf("%w: malformed reply: %v", control.ErrProtocol, err)
	}
	// The server answers a request it cannot decode with a null (or absent)
	// id, even when the request carried one. Only that bad-request failure
	// is accepted as the reply to the in-flight request; an explicit id of 0
	// is a mismatch like any other.
	var idOnly struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(raw, &idOnly); err != nil {
		return control.Reply{}, fmt.Errorf("%w: malformed reply id: %v", control.ErrProtocol, err)
	}
	idNull := len(idOnly.ID) == 0 || string(idOnly.ID) == "null"
	switch {
	case idNull && !rep.OK && rep.ErrorCode == "bad-request":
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

// Close closes the connection. It is idempotent.
func (t *transport) Close() error {
	// Not taking mu: Close must be able to unblock a RoundTrip in progress.
	return t.conn.Close()
}

func (t *transport) closeLocked() error {
	t.closed = true
	return t.conn.Close()
}

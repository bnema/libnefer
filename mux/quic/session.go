package quic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	quicgo "github.com/quic-go/quic-go"
)

const (
	// defaultMaxStreams is the default of Config.MaxStreams.
	defaultMaxStreams = 100
	// raceDelay is the head start of an address over the next one.
	raceDelay = 250 * time.Millisecond
)

// accepted is what the server answers to the right credentials.
const accepted = "ok"

var (
	errAnswer   = errors.New("quic: unexpected answer to the credentials")
	errCanceled = fmt.Errorf("quic: stream canceled: %w", io.ErrClosedPipe)
)

// Session is an authenticated connection with any number of streams, which the
// client opens and the server accepts: on the other side, OpenStream and
// AcceptStream wait until ctx ends. Its methods may be called concurrently.
//
// Data that one stream misses does not hold up the others, but they share the
// line. A stream that is not read keeps a part of what the session may have on
// its way, 64 MiB for the client: read each one to its end, or call CancelRead.
type Session struct {
	conn *quicgo.Conn
}

// Stream is one two-way stream of bytes of a Session. One goroutine may read
// while another one writes.
type Stream struct {
	stream *quicgo.Stream
}

// SessionServer waits for the one client that holds its Readiness, as Server
// does, and gives a Session.
type SessionServer struct {
	server *Server
}

// NewSessionServer is NewServer for a Session. The client uses DialSession.
func NewSessionServer(c Config) (*SessionServer, Readiness, error) {
	streams := int64(c.MaxStreams)
	if streams == 0 {
		streams = defaultMaxStreams
	}
	// The stream of the credentials keeps its place for good, see AcceptStream.
	server, readiness, err := newServerOf(c, streams+1)
	if err != nil {
		return nil, Readiness{}, err
	}
	return &SessionServer{server}, readiness, nil
}

// Accept is Server.Accept, and tells the client that it is accepted.
func (s *SessionServer) Accept(ctx context.Context) (*Session, error) {
	if s == nil {
		return nil, errNilServer
	}
	conn, err := s.server.Accept(ctx)
	if err != nil {
		return nil, err
	}
	err = conn.Send([]byte(accepted))
	if err != nil {
		conn.abort("not accepted")
		return nil, err
	}
	return conn.session(), nil
}

// Close is Server.Close. The session returned by Accept stays open.
func (s *SessionServer) Close() error { return s.server.Close() }

// session gives up the first stream, whose messages are over.
func (c *Conn) session() *Session {
	_ = c.framer.Close() // ends its goroutine
	_ = c.stream.Close()
	return &Session{c.conn}
}

// DialSession connects to the SessionServer described by r. It tries
// r.SSHAddress and every address of addr, a host and port, each a moment after
// the one before, and keeps the first that answers with the right certificate.
// timeout bounds the whole call; zero means 15 s.
//
// Unlike Dial, it returns once the server has accepted the credentials: the
// error is ErrRefused when it did not, and a *DialError when no address
// answered.
func DialSession(ctx context.Context, addr string, r Readiness, c Config, timeout time.Duration) (*Session, error) {
	record, pin, err := r.decode()
	if err != nil {
		return nil, err
	}
	defer record.erase()
	d := readinessDialer(addr, r, pin, c, timeout)
	if err := d.validate(); err != nil {
		return nil, err
	}
	d.streams = true
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	conn, err := d.race(ctx)
	if err != nil {
		return nil, err
	}
	if err := introduce(ctx, conn, record); err != nil {
		conn.abort("not authenticated")
		return nil, err
	}
	return conn.session(), nil
}

// introduce sends the credentials and waits for the answer. On an error, conn is
// of no use.
func introduce(ctx context.Context, conn *Conn, record authRecord) error {
	message, err := json.Marshal(record)
	defer clear(message)
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.conn.CloseWithError(codeReset, "dial ended") })
	var answer []byte
	if err = conn.Send(message); err == nil {
		answer, err = conn.RecvBounded(uint64(len(accepted)))
	}
	switch {
	case !stop():
		return fmt.Errorf("%w: %w", errAuth, ctx.Err())
	case errors.Is(err, io.EOF):
		return ErrRefused // it closed the connection without an answer
	case err != nil:
		return err
	case string(answer) != accepted:
		return errAnswer
	}
	return nil
}

// race dials the preferred address, then those of the host, each raceDelay after
// the one before, until one answers.
func (d dialer) race(ctx context.Context) (*Conn, error) {
	return d.raceWith(ctx, func(ctx context.Context, addr *net.UDPAddr) (*Conn, error) { return d.attempt(ctx, addr, 0) })
}

func (d dialer) raceWith(ctx context.Context, dial func(context.Context, *net.UDPAddr) (*Conn, error)) (*Conn, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		running sync.WaitGroup
		mu      sync.Mutex // holds what follows
		winner  *Conn
		failed  = make(map[int]DialAttempt) // by the place in the order
	)
	fail := func(place int, addr string, err error) {
		mu.Lock()
		defer mu.Unlock()
		failed[place] = DialAttempt{Addr: addr, Err: err}
	}
	try := func(place int, addr *net.UDPAddr, at time.Time) {
		running.Go(func() {
			select {
			case <-time.After(time.Until(at)):
			case <-ctx.Done():
			}
			if ctx.Err() != nil { // also when both were ready
				return
			}
			conn, err := dial(ctx, addr)
			if err != nil {
				fail(place, addr.String(), err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if winner != nil {
				conn.abort("another address answered")
				return
			}
			winner = conn
			cancel()
		})
	}
	next := time.Now()
	if d.preferred.IsValid() {
		try(0, net.UDPAddrFromAddrPort(d.preferred), next)
		next = next.Add(raceDelay)
	}
	addrs, err := d.resolve(ctx, d.addr)
	if err != nil {
		fail(1, d.addr, err)
	}
	if now := time.Now(); next.Before(now) {
		next = now // the resolution took longer than the head start
	}
	for i, addr := range addrs {
		if d.preferred.IsValid() && addr.AddrPort() == d.preferred {
			continue
		}
		try(1+i, addr, next)
		next = next.Add(raceDelay)
	}
	running.Wait()
	if winner == nil {
		attempts := make([]DialAttempt, 0, len(failed))
		for _, place := range slices.Sorted(maps.Keys(failed)) {
			attempts = append(attempts, failed[place])
		}
		return nil, &DialError{Attempts: attempts, interrupted: ctx.Err()}
	}
	return winner, nil
}

// OpenStream opens a stream. It waits while MaxStreams of them are open. The
// server learns of the stream with its first bytes, or its end.
func (s *Session) OpenStream(ctx context.Context) (*Stream, error) {
	stream, err := s.conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, streamError(err)
	}
	return &Stream{stream}, nil
}

// AcceptStream waits for a stream of the client.
func (s *Session) AcceptStream(ctx context.Context) (*Stream, error) {
	stream, err := s.conn.AcceptStream(ctx)
	if err != nil {
		return nil, streamError(err)
	}
	// Its place is free for another one once it ends. That of the credentials is
	// never given back, so that MaxStreams is exact.
	stream.ReleaseStreamCredit()
	return &Stream{stream}, nil
}

// Done is closed once the session has ended, for any reason.
func (s *Session) Done() <-chan struct{} { return s.conn.Context().Done() }

// Close ends the session and its streams at once: what they still had to send is
// dropped.
func (s *Session) Close() error { return s.conn.CloseWithError(codeClosed, "closed") }

// Read returns io.EOF once the peer has closed the stream and all was read. Any
// other end is another error: net.ErrClosed when either side closed the session,
// ErrLost when it was lost.
func (s *Stream) Read(b []byte) (int, error) {
	n, err := s.stream.Read(b)
	return n, streamError(err)
}

// Write returns once b is handed to QUIC, which does not mean that the peer has
// received it. The error is io.ErrClosedPipe once the peer reads no more.
func (s *Stream) Write(b []byte) (int, error) {
	n, err := s.stream.Write(b)
	return n, streamError(err)
}

// Close ends what this side writes, after what is written. What the peer writes
// is still to be read to its end, or refused with CancelRead: until then the
// stream counts as open. It must not be called during a Write.
func (s *Stream) Close() error {
	if err := s.stream.Close(); err != nil { // only for a peer that reads no more
		return errCanceled
	}
	return nil
}

// CancelRead refuses the rest of what the peer writes, and ends a Read.
func (s *Stream) CancelRead() { s.stream.CancelRead(streamCodeClosed) }

// SetReadDeadline is that of net.Conn.
func (s *Stream) SetReadDeadline(t time.Time) error { return s.stream.SetReadDeadline(t) }

// SetWriteDeadline is that of net.Conn. A write that it cuts may have sent a
// part.
func (s *Stream) SetWriteDeadline(t time.Time) error { return s.stream.SetWriteDeadline(t) }

// streamError keeps io.EOF for the end of a stream, where mapError also gives it
// for that of the connection.
func streamError(err error) error {
	var appErr *quicgo.ApplicationError
	var streamErr *quicgo.StreamError
	switch {
	case err == nil, err == io.EOF, errors.Is(err, os.ErrDeadlineExceeded),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.As(err, &appErr):
		return fmt.Errorf("quic: session closed: %w", net.ErrClosed)
	case errors.As(err, &streamErr):
		return errCanceled
	case errors.Is(err, quicgo.ErrStreamClosed):
		return fmt.Errorf("quic: write after Close: %w", io.ErrClosedPipe)
	}
	return fmt.Errorf("%w: %w", ErrLost, withoutPeerText(err))
}

package quic

import (
	"context"
	"crypto/tls"
	"errors"
	"sync"
	"time"

	quicgo "github.com/quic-go/quic-go"
)

const (
	// defaultMaxPending is the default admission bound of a listener.
	defaultMaxPending = 4
	// acceptStreamBudget bounds the wait for the client's stream in accept.
	acceptStreamBudget = 5 * time.Second
)

// listener accepts QUIC connections. At most maxPending of them hold an
// admission slot; others are closed at once.
type listener struct {
	ln         *quicgo.Listener
	maxPending int

	pendingMu sync.Mutex
	pending   int

	closeOnce sync.Once
	closeErr  error
}

// listen binds addr, or a loopback port when addr is empty. A zero maxPending
// selects defaultMaxPending.
func listen(addr string, cert tls.Certificate, config Config, maxPending int) (*listener, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	return listenQUIC(addr, serverTLSConfig(cert, config.Protocol), serverQUICConfig(config), maxPending)
}

// listenQUIC is listen with explicit QUIC settings.
func listenQUIC(addr string, tlsConf *tls.Config, conf *quicgo.Config, maxPending int) (*listener, error) {
	if maxPending < 0 {
		return nil, errors.New("quic: negative admission bound")
	}
	if maxPending == 0 {
		maxPending = defaultMaxPending
	}
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	// ListenAddr, unlike ListenAddrEarly, never accepts 0-RTT.
	ln, err := quicgo.ListenAddr(addr, tlsConf, conf)
	if err != nil {
		return nil, err
	}
	return &listener{ln: ln, maxPending: maxPending}, nil
}

// admitted is a connection that still holds its admission slot. The caller must
// call release once it has authenticated or refused the peer. deadline bounds
// the opening of the stream and the authentication together.
type admitted struct {
	conn     *Conn
	release  func()
	deadline time.Time
}

// accept returns the next connection without authenticating the peer.
func (l *listener) accept() (*Conn, error) {
	a, err := l.admitOne(context.Background(), acceptStreamBudget)
	if err != nil {
		return nil, err
	}
	a.release()
	return a.conn, nil
}

// admitOne waits for a connection whose client opens its stream within budget,
// and skips the others. The budget starts when the connection is admitted.
func (l *listener) admitOne(ctx context.Context, budget time.Duration) (admitted, error) {
	for {
		if err := ctx.Err(); err != nil {
			return admitted{}, err
		}
		conn, err := l.ln.Accept(ctx)
		if err != nil {
			return admitted{}, err
		}
		if !l.admit() {
			_ = conn.CloseWithError(codeReset, "admission full")
			continue
		}
		deadline := time.Now().Add(budget)
		streamCtx, cancel := context.WithDeadline(ctx, deadline)
		stream, err := conn.AcceptStream(streamCtx)
		cancel()
		if err != nil {
			l.release()
			_ = conn.CloseWithError(codeReset, "stream contract")
			continue
		}
		return admitted{
			conn:     newConn(conn, stream, nil),
			release:  sync.OnceFunc(l.release),
			deadline: deadline,
		}, nil
	}
}

func (l *listener) admit() bool {
	l.pendingMu.Lock()
	defer l.pendingMu.Unlock()
	if l.pending >= l.maxPending {
		return false
	}
	l.pending++
	return true
}

func (l *listener) release() {
	l.pendingMu.Lock()
	defer l.pendingMu.Unlock()
	l.pending--
}

// close stops the listener. Accepted connections stay open.
func (l *listener) close() error {
	l.closeOnce.Do(func() { l.closeErr = l.ln.Close() })
	return l.closeErr
}

// addr returns the bound address.
func (l *listener) addr() string { return l.ln.Addr().String() }

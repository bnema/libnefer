package quic

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	quicgo "github.com/quic-go/quic-go"
)

const (
	// defaultMaxPending is the default admission bound of a listener.
	defaultMaxPending = 4
	// minAdmission is how long a client keeps its slot when others wait. The
	// client sends its credentials with the end of the handshake, so this covers
	// one lost packet, not more.
	minAdmission = 500 * time.Millisecond
)

// listener accepts QUIC connections and checks at most maxPending of them at
// once.
type listener struct {
	ln         *quicgo.Listener
	maxPending int
	streams    bool // for a Session

	closeOnce sync.Once
	closeErr  error
}

// listen binds addr, or a loopback port when addr is empty. A zero maxPending
// selects defaultMaxPending. A client may have streams streams open.
func listen(addr string, cert tls.Certificate, config Config, maxPending int, streams int64) (*listener, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	ln, err := listenQUIC(addr, serverTLSConfig(cert, config.Protocol), serverQUICConfig(config, streams), maxPending)
	if err != nil {
		return nil, err
	}
	ln.streams = streams > 1
	return ln, nil
}

// listenPorts is listen on every network interface, at a free port of config.
func listenPorts(cert tls.Certificate, config Config, streams int64) (*listener, error) {
	if config.FirstPort == 0 {
		return listen(":0", cert, config, defaultMaxPending, streams)
	}
	count := config.LastPort - config.FirstPort + 1
	start := rand.IntN(count)
	for i := range count {
		addr := ":" + strconv.Itoa(config.FirstPort+(start+i)%count)
		ln, err := listen(addr, cert, config, defaultMaxPending, streams)
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) {
			return ln, err
		}
	}
	return nil, fmt.Errorf("quic: no free port from %d to %d", config.FirstPort, config.LastPort)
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

// first returns the first client that check accepts, and closes the others. A
// client has budget to open its stream and pass check. When every slot is
// taken, a new client gets the slot of the oldest one as soon as that one has
// had it for minAdmission: a client that says nothing cannot hold the others up
// for its whole budget, and an honest one still has the time to answer.
//
// Every client given to check is closed or returned before first returns.
func (l *listener) first(ctx context.Context, budget time.Duration, check func(context.Context, *Conn) error) (*Conn, error) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var clients sync.WaitGroup
	winner := make(chan *Conn, 1)
	slots := make(chan struct{}, l.maxPending)

	err := l.admitClients(ctx, slots, func(raw *quicgo.Conn) admitted {
		clientCtx, cancel := context.WithTimeout(ctx, budget)
		clients.Go(func() {
			defer func() { <-slots }()
			defer cancel()
			conn, err := l.openPeer(clientCtx, raw)
			if err != nil {
				return
			}
			if check(clientCtx, conn) == nil {
				select {
				case winner <- conn:
					stop()
					return
				default:
				}
			}
			conn.abort("not authenticated")
		})
		return admitted{ctx: clientCtx, cancel: cancel, since: time.Now()}
	})
	stop()
	clients.Wait()
	select {
	case conn := <-winner:
		return conn, nil
	default:
		return nil, err
	}
}

// admitted is a client that holds a slot until some time after ctx ends.
type admitted struct {
	ctx    context.Context
	cancel context.CancelFunc
	since  time.Time
}

// admitClients calls start for each connection, once it holds a slot, until ctx
// ends or the listener closes. start must give the slot back.
func (l *listener) admitClients(ctx context.Context, slots chan struct{}, start func(*quicgo.Conn) admitted) error {
	var clients []admitted // oldest first
	for {
		conn, err := l.ln.Accept(ctx)
		if err != nil {
			return err
		}
		clients = slices.DeleteFunc(clients, func(a admitted) bool { return a.ctx.Err() != nil })
		if err := waitSlot(ctx, slots, clients); err != nil {
			_ = conn.CloseWithError(codeReset, "not accepted")
			return err
		}
		clients = append(clients, start(conn))
	}
}

// waitSlot takes a slot, and ends the oldest client if none is free in time.
func waitSlot(ctx context.Context, slots chan struct{}, clients []admitted) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(clients) > 0 {
		oldest := clients[0]
		timer := time.NewTimer(time.Until(oldest.since.Add(minAdmission)))
		defer timer.Stop()
		select {
		case slots <- struct{}{}:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			// A slot can be free too: the oldest client must then stay.
			select {
			case slots <- struct{}{}:
				return nil
			default:
				oldest.cancel()
			}
		}
	}
	select {
	case slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// openPeer waits for the client's first stream. It closes conn on failure.
func (l *listener) openPeer(ctx context.Context, conn *quicgo.Conn) (*Conn, error) {
	stream, err := conn.AcceptStream(ctx)
	if err != nil {
		_ = conn.CloseWithError(codeReset, "stream contract")
		return nil, err
	}
	return newConn(conn, stream, nil, l.streams), nil
}

// close stops the listener and closes the connections still in its queue, which
// quic-go leaves open. Accepted connections stay open: quic-go closes the socket
// only after the last one.
func (l *listener) close() error {
	l.closeOnce.Do(func() {
		l.closeErr = l.ln.Close()
		for {
			conn, err := l.ln.Accept(context.Background())
			if err != nil {
				return
			}
			_ = conn.CloseWithError(codeReset, "not accepted")
		}
	})
	return l.closeErr
}

// addr returns the bound address.
func (l *listener) addr() string { return l.ln.Addr().String() }

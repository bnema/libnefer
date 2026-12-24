// Package quic carries messages between two machines over one authenticated
// QUIC stream. Each message is framed as in package frame. The server presents
// a certificate made for the occasion, and the client accepts only that one, by
// its SHA-256 fingerprint.
//
// NewServer makes the certificate and one-time credentials. The application
// carries them to the client in a Readiness, over a channel that is already
// secure, and the client passes it to Dial.
package quic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"

	quicgo "github.com/quic-go/quic-go"

	"bnema.dev/libnefer/mux/frame"
)

// maxSkippedProbes bounds the zero-length dial probes one receive skips. A dial
// sends one; a peer that sends many is stalling the reader.
const maxSkippedProbes = 4

// Application close codes.
const (
	codeClosed quicgo.ApplicationErrorCode = 0
	codeReset  quicgo.ApplicationErrorCode = 1
)

const streamCodeClosed quicgo.StreamErrorCode = 0

var (
	errProtocol     = errors.New("quic: Config.Protocol is empty")
	errServerName   = errors.New("quic: Config.ServerName is empty")
	errTimeout      = errors.New("quic: negative timeout")
	errNotConnected = errors.New("quic: connection is closed")
	errFingerprint  = errors.New("quic: certificate fingerprint mismatch")
)

// Config describes one end of a connection. Both ends must use the same
// Protocol. A zero duration selects the default.
type Config struct {
	// Protocol is the ALPN name of the application protocol, such as "app/1".
	// Peers with different names do not connect. Required.
	Protocol string
	// ServerName is the TLS server name: the server puts it in its certificate
	// and the client sends it. It does not authenticate the server, the
	// certificate fingerprint does. Required.
	ServerName string
	// KeepAlivePeriod defaults to 2 s. A short period keeps NAT bindings open
	// and resumes traffic soon after a network outage.
	KeepAlivePeriod time.Duration
	// MaxIdleTimeout defaults to 60 s. A connection whose peer stays silent for
	// that long is lost; shorter outages are survived.
	MaxIdleTimeout time.Duration
	// HandshakeIdleTimeout defaults to 5 s.
	HandshakeIdleTimeout time.Duration
}

func (c Config) validate() error {
	switch {
	case c.Protocol == "":
		return errProtocol
	case c.ServerName == "":
		return errServerName
	case c.KeepAlivePeriod < 0 || c.MaxIdleTimeout < 0 || c.HandshakeIdleTimeout < 0:
		return errTimeout
	}
	return nil
}

// noIncomingStreams disables incoming streams. For quic-go, 0 means its default
// of 100 streams.
const noIncomingStreams int64 = -1

// baseQUICConfig returns the settings shared by both roles. It admits no
// incoming stream.
func baseQUICConfig(config Config) *quicgo.Config {
	orDefault := func(d, fallback time.Duration) time.Duration {
		if d == 0 {
			return fallback
		}
		return d
	}
	return &quicgo.Config{
		// 1200-byte packets fit the 1280-byte minimum MTU of IPv6 with their
		// headers. On VPN interfaces with a small MTU, the larger default of
		// quic-go fails with EMSGSIZE before path MTU discovery can run.
		InitialPacketSize:     1200,
		KeepAlivePeriod:       orDefault(config.KeepAlivePeriod, 2*time.Second),
		MaxIdleTimeout:        orDefault(config.MaxIdleTimeout, 60*time.Second),
		HandshakeIdleTimeout:  orDefault(config.HandshakeIdleTimeout, 5*time.Second),
		MaxIncomingStreams:    noIncomingStreams,
		MaxIncomingUniStreams: noIncomingStreams,
	}
}

// serverQUICConfig admits the client's single bidirectional stream.
func serverQUICConfig(config Config) *quicgo.Config {
	conf := baseQUICConfig(config)
	conf.MaxIncomingStreams = 1
	return conf
}

// clientQUICConfig admits no stream: the server never opens one.
func clientQUICConfig(config Config) *quicgo.Config {
	return baseQUICConfig(config)
}

func serverTLSConfig(cert tls.Certificate, protocol string) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{protocol},
	}
}

// clientTLSConfig replaces the verification of the certificate chain and host
// name with the exact fingerprint of the server certificate.
func clientTLSConfig(config Config, pin []byte) *tls.Config {
	return &tls.Config{
		ServerName:         config.ServerName,
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{config.Protocol},
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 || !slices.Equal(fingerprint(rawCerts[0]), pin) {
				return errFingerprint
			}
			return nil
		},
	}
}

// Conn carries messages over the single bidirectional stream of one QUIC
// connection. If the peer opens another stream, the connection ends. Its
// methods may be called concurrently.
type Conn struct {
	conn   *quicgo.Conn
	stream *quicgo.Stream
	framer *frame.Framer

	closeOnce sync.Once
	closeErr  error
	// closed is closed once the QUIC connection has ended after Close.
	closed chan struct{}
}

// newConn takes over a connection and its single stream. packetConn is the
// local socket to close with the connection, or nil when a listener owns it.
func newConn(conn *quicgo.Conn, stream *quicgo.Stream, packetConn net.PacketConn) *Conn {
	c := &Conn{conn: conn, stream: stream, closed: make(chan struct{})}
	c.framer = frame.NewFramer(stream, stream, c.cancelRead)
	guardSingleStream(conn)
	if packetConn != nil {
		go func() {
			<-conn.Context().Done()
			_ = packetConn.Close()
		}()
	}
	return c
}

// guardSingleStream closes the connection as soon as the peer opens another
// stream, at any time. The stream limits already refuse one; this is a second
// line of defense.
//
// The accept calls are never cancelled: quic-go can hand a queued stream to a
// cancelled call, which would hide the violation.
func guardSingleStream(conn *quicgo.Conn) {
	go func() {
		if _, err := conn.AcceptStream(context.Background()); err == nil {
			_ = conn.CloseWithError(codeReset, "extra bidirectional stream")
		}
	}()
	go func() {
		if _, err := conn.AcceptUniStream(context.Background()); err == nil {
			_ = conn.CloseWithError(codeReset, "forbidden unidirectional stream")
		}
	}()
}

// Send writes one message and returns once it is handed to QUIC, which does not
// mean that the peer has received it. An empty message is refused with
// frame.ErrZeroLength, and one above frame.AbsoluteLimit with
// frame.ErrTooLarge.
func (c *Conn) Send(message []byte) error {
	return mapError(c.framer.Send(message))
}

// Recv waits for the next message. The caller owns the returned slice. Recv
// returns io.EOF once either side has closed the connection.
func (c *Conn) Recv() ([]byte, error) {
	return recvSkippingProbes(c.framer.Recv)
}

// RecvBounded is Recv with a size limit. A longer message is refused with
// frame.ErrTooLarge before any memory is allocated for it; the connection is
// then unusable, because the message stays unread.
func (c *Conn) RecvBounded(limit uint64) ([]byte, error) {
	return recvSkippingProbes(func() ([]byte, error) { return c.framer.RecvBounded(limit) })
}

// recvSkippingProbes reads one message and skips at most maxSkippedProbes dial
// probes before it.
func recvSkippingProbes(read func() ([]byte, error)) ([]byte, error) {
	for skipped := 0; ; skipped++ {
		message, err := read()
		if errors.Is(err, frame.ErrZeroLength) && skipped < maxSkippedProbes {
			continue
		}
		if err != nil {
			return nil, mapError(err)
		}
		return message, nil
	}
}

// gracefulCloseWindow is how long the QUIC connection outlives Close, so that
// the last message can still be transmitted.
const gracefulCloseWindow = time.Second

// Close ends the connection and unblocks Send and Recv. Messages already sent
// are still transmitted in the background for up to one second: a process about
// to exit calls WaitClosed after Close to not lose them.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		// This starts first: when the peer no longer reads, only the end of the
		// connection unblocks the writer that framer.Close waits for.
		go c.closeAfterWindow()
		c.closeErr = c.framer.Close()
		// The writer is done, so this ends the stream after the last message.
		_ = c.stream.Close()
	})
	return c.closeErr
}

// abort ends the connection at once and drops what is still queued.
func (c *Conn) abort(reason string) {
	_ = c.conn.CloseWithError(codeReset, reason)
	_ = c.Close()
	<-c.closed
}

// closeAfterWindow ends the QUIC connection after gracefulCloseWindow, unless
// the peer ends it first. Ending it at once would discard the messages still
// queued.
func (c *Conn) closeAfterWindow() {
	defer close(c.closed)
	timer := time.NewTimer(gracefulCloseWindow)
	defer timer.Stop()
	select {
	case <-c.conn.Context().Done():
	case <-timer.C:
		_ = c.conn.CloseWithError(codeClosed, "closed")
	}
}

// WaitClosed waits until the QUIC connection has ended after Close, at most
// about one second later. It returns the error of ctx if ctx ends first, which
// always happens when Close is not called.
func (c *Conn) WaitClosed(ctx context.Context) error {
	select {
	case <-c.closed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// cancelRead unblocks Recv when the framer closes. Close ends the send side
// later, once the writer is done.
func (c *Conn) cancelRead() error {
	c.stream.CancelRead(streamCodeClosed)
	return nil
}

// mapError turns the end of the connection or stream by either side into
// io.EOF.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, frame.ErrClosed) {
		return errNotConnected
	}
	var appErr *quicgo.ApplicationError
	var streamErr *quicgo.StreamError
	if errors.As(err, &appErr) || errors.As(err, &streamErr) {
		return io.EOF
	}
	return err
}

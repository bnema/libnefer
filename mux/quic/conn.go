// Package quic carries messages between two machines over one authenticated
// QUIC stream. Each message is framed as in package frame. The server presents
// a certificate made for the occasion, and the client accepts only that one, by
// its SHA-256 fingerprint.
//
// A Session has any number of byte streams instead: see NewSessionServer and
// DialSession.
//
// NewServer makes the certificate and one-time credentials. The application
// carries them to the client in a Readiness, over a channel that is already
// secure, and the client passes it to Dial.
//
// quic-go writes a warning with the standard log package, once per process, when
// the system does not allow large enough UDP buffers. A program that draws on the
// terminal can turn it off by setting QUIC_GO_DISABLE_RECEIVE_BUFFER_WARNING=true
// in its environment, or redirect the log package. This package does neither.
package quic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	quicgo "github.com/quic-go/quic-go"

	"bnema.dev/libnefer/mux/frame"
)

// maxSkippedProbes bounds the zero-length dial probes one receive skips. A dial
// sends one; a peer that sends many is stalling the reader.
const maxSkippedProbes = 4

// Application close codes. Peers of other versions send them too: codeReset
// never follows a normal Close.
const (
	codeClosed quicgo.ApplicationErrorCode = 0
	codeReset  quicgo.ApplicationErrorCode = 1
)

const streamCodeClosed quicgo.StreamErrorCode = 0

// ErrLost reports a connection that neither side closed: the peer was silent
// for too long, the network failed or QUIC itself did. The error also wraps the
// cause.
var ErrLost = errors.New("quic: connection lost")

// ErrRefused reports a connection that the peer refused instead of closing it: a
// server does so with wrong or used credentials, or when it has no place or is
// closed.
var ErrRefused = errors.New("quic: connection refused by the peer")

var (
	errProtocol    = errors.New("quic: Config.Protocol is empty")
	errServerName  = errors.New("quic: Config.ServerName is empty")
	errTimeout     = errors.New("quic: negative timeout")
	errMaxStreams  = errors.New("quic: Config.MaxStreams is negative or too large")
	errPorts       = errors.New("quic: invalid range of ports")
	errFingerprint = errors.New("quic: certificate fingerprint mismatch")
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
	// MaxStreams is how many streams of a Session may be open at once. The
	// server applies it. It defaults to 100, with a maximum of 4096: a client that
	// is not authenticated yet can already make the server keep that many. A Conn
	// ignores it.
	MaxStreams int
	// FirstPort and LastPort bound the UDP port of a server, so that a firewall
	// can let it through. Without them, the system picks any free port.
	FirstPort, LastPort int
}

// maxStreams bounds Config.MaxStreams.
const maxStreams = 4096

// Validate reports a configuration that NewServer and Dial refuse.
func (c Config) Validate() error {
	switch {
	case c.Protocol == "":
		return errProtocol
	case c.ServerName == "":
		return errServerName
	case c.KeepAlivePeriod < 0 || c.MaxIdleTimeout < 0 || c.HandshakeIdleTimeout < 0:
		return errTimeout
	case c.MaxStreams < 0 || c.MaxStreams > maxStreams:
		return errMaxStreams
	case (c.FirstPort != 0 || c.LastPort != 0) && (c.FirstPort < 1 || c.LastPort < c.FirstPort || c.LastPort > 65535):
		return errPorts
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

// serverQUICConfig admits streams bidirectional streams of the client: one for a
// Conn, more for a Session.
func serverQUICConfig(config Config, streams int64) *quicgo.Config {
	conf := baseQUICConfig(config)
	conf.MaxIncomingStreams = streams
	conf.RequireStreamCreditRelease = streams > 1
	return conf
}

// sessionWindow is what the server of a Session may have on its way to the
// client, over all the streams. The default starts so low that two streams that
// are not read would stop the others.
const sessionWindow = 64 << 20

// clientQUICConfig admits no stream: the server never opens one.
func clientQUICConfig(config Config, streams bool) *quicgo.Config {
	conf := baseQUICConfig(config)
	if streams {
		conf.InitialConnectionReceiveWindow, conf.MaxConnectionReceiveWindow = sessionWindow, sessionWindow
	}
	return conf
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

	recvMu sync.Mutex
	reader messageReader // guarded by recvMu

	closing   atomic.Bool // Close was called
	closeOnce sync.Once
	closeErr  error
	// closed is closed once the QUIC connection has ended after Close.
	closed chan struct{}
}

// newConn takes over a connection and its first stream, the only one unless
// streams is set. packetConn is the local socket to close with the connection, or
// nil when a listener owns it.
func newConn(conn *quicgo.Conn, stream *quicgo.Stream, packetConn net.PacketConn, streams bool) *Conn {
	c := &Conn{conn: conn, stream: stream, closed: make(chan struct{})}
	c.reader.stream = stream
	c.framer = frame.NewFramer(&c.reader, stream, c.cancelRead)
	if !streams {
		guardSingleStream(conn)
	}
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

// messageReader reads the stream and knows whether a message has started.
type messageReader struct {
	stream  *quicgo.Stream
	started bool
}

func (r *messageReader) Read(p []byte) (int, error) {
	n, err := r.stream.Read(p)
	r.started = r.started || n > 0
	return n, err
}

// Send writes one message and returns once it is handed to QUIC, which does not
// mean that the peer has received it: an application that must know needs an
// answer from the peer.
//
// An empty message is refused with frame.ErrZeroLength, and one above
// frame.AbsoluteLimit with frame.ErrTooLarge. Send returns frame.ErrClosed after
// Close, io.EOF once the peer has closed the connection, ErrRefused if the peer
// refused it, and ErrLost if the connection was lost.
func (c *Conn) Send(message []byte) error {
	err := mapError(c.framer.Send(message))
	if err == io.EOF && c.closing.Load() {
		return frame.ErrClosed
	}
	return err
}

// Recv waits for the next message. The caller owns the returned slice. Recv
// returns io.EOF after Close, and once the peer has closed the connection
// between two messages. It returns io.ErrUnexpectedEOF if the peer closed it
// inside a message, ErrRefused if the peer refused the connection, and ErrLost if
// the connection was lost.
func (c *Conn) Recv() ([]byte, error) {
	return c.recv(c.framer.Recv)
}

// RecvBounded is Recv with a size limit. A longer message is refused with
// frame.ErrTooLarge before any memory is allocated for it; the connection is
// then unusable, because the message stays unread.
func (c *Conn) RecvBounded(limit uint64) ([]byte, error) {
	return c.recv(func() ([]byte, error) { return c.framer.RecvBounded(limit) })
}

func (c *Conn) recv(read func() ([]byte, error)) ([]byte, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()
	message, err := recvSkippingProbes(func() ([]byte, error) {
		c.reader.started = false
		return read()
	})
	err = mapError(err)
	if err == io.EOF && c.reader.started && !c.closing.Load() {
		err = io.ErrUnexpectedEOF
	}
	return message, err
}

// recvSkippingProbes reads one message and skips at most maxSkippedProbes dial
// probes before it.
func recvSkippingProbes(read func() ([]byte, error)) ([]byte, error) {
	for skipped := 0; ; skipped++ {
		message, err := read()
		if errors.Is(err, frame.ErrZeroLength) && skipped < maxSkippedProbes {
			continue
		}
		return message, err
	}
}

// gracefulCloseWindow is how long the QUIC connection outlives Close, so that
// the last message can still be transmitted.
const gracefulCloseWindow = time.Second

// Close ends the connection and unblocks Send and Recv. It usually returns at
// once, but can take about one second when a Send is blocked because the peer
// does not read.
//
// Messages already sent are still transmitted in the background for up to one
// second: a process about to exit calls WaitClosed after Close, or they are
// lost.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		c.closing.Store(true)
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
// always happens when Close is not called. A nil error does not mean that the
// peer has read the last messages.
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
// io.EOF, a refusal by the peer into ErrRefused, and any other failure of the
// connection into ErrLost.
func mapError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, frame.ErrClosed), errors.Is(err, frame.ErrTooLarge), errors.Is(err, frame.ErrZeroLength),
		err == io.EOF, err == io.ErrUnexpectedEOF:
		return err
	}
	var appErr *quicgo.ApplicationError
	var streamErr *quicgo.StreamError
	if errors.As(err, &appErr) {
		if appErr.Remote && appErr.ErrorCode == codeReset {
			return ErrRefused
		}
		return io.EOF
	}
	if errors.As(err, &streamErr) {
		return io.EOF
	}
	return fmt.Errorf("%w: %w", ErrLost, withoutPeerText(err))
}

// withoutPeerText drops the message that the peer chose from a QUIC error, and
// keeps its code: the message can hold anything, terminal escapes included.
func withoutPeerText(err error) error {
	var appErr *quicgo.ApplicationError
	if errors.As(err, &appErr) && appErr.Remote {
		clean := *appErr
		clean.ErrorMessage = ""
		return &clean
	}
	var transportErr *quicgo.TransportError
	if errors.As(err, &transportErr) && transportErr.Remote {
		clean := *transportErr
		clean.ErrorMessage = ""
		return &clean
	}
	return err
}

package quic

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	quicgo "github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/frame"
)

var testConfig = Config{Protocol: "test/1", ServerName: "test-server"}

// real I/O: opens real QUIC UDP sockets.
func TestQUICMessageRoundTrip(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	require.Len(t, fingerprint, 32)

	listener, err := listen("127.0.0.1:0", cert, testConfig, 4)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()

	accepted := make(chan *Conn, 1)
	go func() {
		conn, err := listener.accept()
		if err != nil {
			return
		}
		accepted <- conn
	}()

	dialer := newDialer(listener.addr(), testConfig, fingerprint, 10*time.Second)
	client, err := dialer.dial(context.Background())
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	select {
	case server := <-accepted:
		defer func() { _ = server.Close() }()
		payload := []byte("quic message stays exact")
		require.NoError(t, client.Send(payload))
		got, err := server.Recv()
		require.NoError(t, err)
		require.Equal(t, payload, got)
		require.NoError(t, server.Send(payload))
		echo, err := client.Recv()
		require.NoError(t, err)
		require.Equal(t, payload, echo)
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not accept")
	}
}

// real I/O: opens real QUIC UDP sockets.
func TestQUICWrongFingerprintFails(t *testing.T) {
	cert, _, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("127.0.0.1:0", cert, testConfig, 4)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		_, _ = listener.accept()
	}()

	wrong := make([]byte, 32)
	dialer := newDialer(listener.addr(), testConfig, wrong, 5*time.Second)
	_, err = dialer.dial(context.Background())
	require.Error(t, err)
}

func TestQUICConfigUsesTunnelSafeInitialPacketSize(t *testing.T) {
	for _, config := range []*quicgo.Config{clientQUICConfig(testConfig), serverQUICConfig(testConfig)} {
		require.Equal(t, uint16(1200), config.InitialPacketSize)
	}
}

// real I/O: uses real loopback sockets.
func TestQUICConfigValidation(t *testing.T) {
	cert, _, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	negative := testConfig
	negative.KeepAlivePeriod = -time.Second
	_, err = listen("", cert, negative, 4)
	require.ErrorIs(t, err, errTimeout)
	_, err = listen("", cert, testConfig, -1)
	require.Error(t, err)
	// Empty addr selects loopback, never the wildcard.
	listener, err := listen("", cert, testConfig, 4)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()
	require.Contains(t, listener.addr(), "127.0.0.1")
}

// TestQUICOrderlyCloseDeliversFinalMessage is the regression guard for an
// orderly close discarding the message written immediately before it: the
// send side must be FINed, not RESET_STREAMed, so the peer still receives the
// final message before observing EOF.
// real I/O: opens real QUIC UDP sockets.
func TestQUICOrderlyCloseDeliversFinalMessage(t *testing.T) {
	server, client := dialTestPair(t, 1)
	payload := []byte("final message survives an orderly close")
	require.NoError(t, server.Send(payload))
	require.NoError(t, server.Close())

	got, err := client.Recv()
	require.NoError(t, err, "an orderly close must not discard the final message")
	require.Equal(t, payload, got)
	_, err = client.Recv()
	require.ErrorIs(t, err, io.EOF)
}

// real I/O: uses real loopback sockets.
func TestQUICResolveAddrsExpandsLiteralsAndHonorsContext(t *testing.T) {
	addrs, err := resolveAddrs(context.Background(), "127.0.0.1:4433")
	require.NoError(t, err)
	require.Len(t, addrs, 1)
	require.Equal(t, 4433, addrs[0].Port)
	require.True(t, addrs[0].IP.Equal(net.ParseIP("127.0.0.1")))

	addrs, err = resolveAddrs(context.Background(), "[::1]:4433")
	require.NoError(t, err)
	require.Len(t, addrs, 1)
	require.True(t, addrs[0].IP.Equal(net.ParseIP("::1")))

	_, err = resolveAddrs(context.Background(), "127.0.0.1:notaport")
	require.Error(t, err)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = resolveAddrs(canceled, "definitely-not-a-real-host.invalid:4433")
	require.Error(t, err, "resolution must be bounded by the dial context")
}

// TestQUICDialFallsBackAcrossResolvedAddresses proves every resolved address
// is attempted under the one shared dial deadline: a black-holed first
// candidate must not prevent the reachable second from being dialed.
// real I/O: opens real QUIC UDP sockets.
func TestQUICDialFallsBackAcrossResolvedAddresses(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("127.0.0.1:0", cert, testConfig, 4)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()
	accepted := make(chan *Conn, 1)
	go func() {
		if conn, err := listener.accept(); err == nil {
			accepted <- conn
		}
	}()
	_, portText, err := net.SplitHostPort(listener.addr())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)

	dialer := newDialer("placeholder:1", testConfig, fingerprint, 4*time.Second)
	dialer.resolve = func(context.Context, string) ([]*net.UDPAddr, error) {
		return []*net.UDPAddr{
			{IP: net.ParseIP("127.0.0.1"), Port: 1}, // nothing listens here
			{IP: net.ParseIP("127.0.0.1"), Port: port},
		}, nil
	}
	client, err := dialer.dial(context.Background())
	require.NoError(t, err, "the dialer must fail over to a later resolved address")
	defer func() { _ = client.Close() }()

	select {
	case server := <-accepted:
		defer func() { _ = server.Close() }()
		payload := []byte("second address")
		require.NoError(t, client.Send(payload))
		got, err := server.Recv()
		require.NoError(t, err)
		require.Equal(t, payload, got)
	case <-time.After(10 * time.Second):
		t.Fatal("fallback address was not dialed")
	}
}

// real I/O: opens real QUIC UDP sockets.
func TestQUICCloseReportsEOF(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("127.0.0.1:0", cert, testConfig, 4)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()

	accepted := make(chan *Conn, 1)
	go func() {
		conn, err := listener.accept()
		if err != nil {
			return
		}
		accepted <- conn
	}()
	dialer := newDialer(listener.addr(), testConfig, fingerprint, 10*time.Second)
	client, err := dialer.dial(context.Background())
	require.NoError(t, err)

	select {
	case server := <-accepted:
		// A graceful peer close reads as EOF, like IPC/SSH.
		require.NoError(t, server.Close())
		_, err = client.Recv()
		require.ErrorIs(t, err, io.EOF)
		_ = client.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not accept")
		_ = client.Close()
	}
}

// real I/O: opens real QUIC UDP sockets.
func TestQUICProbeSkippedOnce(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("127.0.0.1:0", cert, testConfig, 4)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()

	accepted := make(chan *Conn, 1)
	go func() {
		conn, err := listener.accept()
		if err != nil {
			return
		}
		accepted <- conn
	}()
	dialer := newDialer(listener.addr(), testConfig, fingerprint, 10*time.Second)
	client, err := dialer.dial(context.Background())
	require.NoError(t, err)

	select {
	case server := <-accepted:
		defer func() { _ = server.Close() }()
		defer func() { _ = client.Close() }()
		// The dial probe is skipped silently; the next Recv blocks
		// for real traffic, so close unblocks it with an error.
		received := make(chan error, 1)
		go func() {
			_, err := server.Recv()
			received <- err
		}()
		require.NoError(t, client.Close())
		select {
		case err := <-received:
			require.Error(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("server Recv was not unblocked")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not accept")
		_ = client.Close()
	}
}

// real I/O: opens real QUIC UDP sockets.
func TestQUICCloseUnblocksRecv(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("127.0.0.1:0", cert, testConfig, 4)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()

	accepted := make(chan *Conn, 1)
	go func() {
		conn, err := listener.accept()
		if err != nil {
			return
		}
		accepted <- conn
	}()
	dialer := newDialer(listener.addr(), testConfig, fingerprint, 10*time.Second)
	client, err := dialer.dial(context.Background())
	require.NoError(t, err)

	select {
	case server := <-accepted:
		received := make(chan error, 1)
		go func() {
			_, err := server.Recv()
			received <- err
		}()
		require.NoError(t, client.Close())
		select {
		case err := <-received:
			require.Error(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("server Recv was not unblocked by client close")
		}
		_ = server.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not accept")
		_ = client.Close()
	}
}

// dialTestPair returns the server and client ends of one live connection. The
// listener admits maxStreams bidirectional streams at the QUIC layer.
func dialTestPair(t *testing.T, maxStreams int64) (*Conn, *Conn) {
	t.Helper()
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	conf := serverQUICConfig(testConfig)
	conf.MaxIncomingStreams = maxStreams
	listener, err := listenQUIC("127.0.0.1:0", serverTLSConfig(cert, testConfig.Protocol), conf, 4)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.close() })
	accepted := make(chan *Conn, 1)
	go func() {
		if conn, err := listener.accept(); err == nil {
			accepted <- conn
		}
	}()
	client, err := newDialer(listener.addr(), testConfig, fingerprint, 10*time.Second).dial(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	select {
	case server := <-accepted:
		t.Cleanup(func() { _ = server.Close() })
		return server, client
	case <-time.After(10 * time.Second):
		t.Fatal("listener did not accept")
		return nil, nil
	}
}

// TestQUICUniStreamsTrulyDisabled proves the settings keep quic-go's
// 100-stream library default from leaking in: without a negative limit the
// peer could open unidirectional streams.
// real I/O: opens real QUIC UDP sockets.
func TestQUICUniStreamsTrulyDisabled(t *testing.T) {
	_, client := dialTestPair(t, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := client.conn.OpenUniStreamSync(ctx)
	require.Error(t, err, "unidirectional streams must be truly disabled, not quic-go's 100-stream default")
}

// TestQUICServerCannotOpenStreams proves role-forbidden streams are truly
// disabled on the dialer side: the server never opens streams toward the
// client.
// real I/O: opens real QUIC UDP sockets.
func TestQUICServerCannotOpenStreams(t *testing.T) {
	server, _ := dialTestPair(t, 1)
	openers := map[string]func(context.Context) error{
		"bidi": func(ctx context.Context) error {
			_, err := server.conn.OpenStreamSync(ctx)
			return err
		},
		"uni": func(ctx context.Context) error {
			_, err := server.conn.OpenUniStreamSync(ctx)
			return err
		},
	}
	for name, open := range openers {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			require.Error(t, open(ctx), "the server role must not open streams toward the dialer")
		})
	}
}

// TestQUICDelayedExtraStreamEnforced proves the one-stream contract holds
// for the whole connection lifetime, not just a handshake window: a second
// stream opened well after setup fails the live connection instead of being
// silently tolerated. The listener's explicit limit of two makes the second
// stream admissible at the QUIC layer so the test exercises the lifetime
// guard, not flow control.
// real I/O: opens real QUIC UDP sockets.
func TestQUICDelayedExtraStreamEnforced(t *testing.T) {
	server, client := dialTestPair(t, 2)
	// Land the violation only once the handshake has completed on both sides.
	<-server.conn.HandshakeComplete()
	<-client.conn.HandshakeComplete()
	openCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	extra, err := client.conn.OpenStreamSync(openCtx)
	require.NoError(t, err, "second stream is admissible under the explicit limit")
	defer func() { _ = extra.Close() }()
	// QUIC has no stream-open frame: the peer only learns about the stream
	// when a frame referencing it arrives.
	_, err = extra.Write([]byte("violation"))
	require.NoError(t, err)

	recvErr := make(chan error, 1)
	go func() {
		_, err := server.Recv()
		recvErr <- err
	}()
	select {
	case err := <-recvErr:
		require.Error(t, err, "delayed extra stream must fail the live connection")
	case <-time.After(5 * time.Second):
		t.Fatal("delayed extra stream was not enforced beyond the startup window")
	}
}

// TestQUICDialHasNoStartupGraceLatency proves connection setup does not pay a
// fixed per-connection stream-contract grace window. Each such window cost a
// flat 100ms; ten sequential loopback dials must now finish in a fraction of
// that accumulated cost, even on a loaded race-enabled machine. The bound is
// deliberately loose (well under the ~1s the removed window alone would add)
// so it measures the regression without being a tight timing assertion.
// real I/O: opens real QUIC UDP sockets.
func TestQUICDialHasNoStartupGraceLatency(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("127.0.0.1:0", cert, testConfig, 16)
	require.NoError(t, err)
	accepted := make(chan *Conn, 16)
	acceptorDone := make(chan struct{})
	go func() {
		defer close(acceptorDone)
		for {
			conn, err := listener.accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()

	const dials = 10
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	for range dials {
		client, err := newDialer(listener.addr(), testConfig, fingerprint, 5*time.Second).dial(ctx)
		require.NoError(t, err)
		require.NoError(t, client.Close())
	}
	elapsed := time.Since(start)
	require.Less(t, elapsed, 700*time.Millisecond,
		"sequential dials must not pay a per-connection startup grace window")

	require.NoError(t, listener.close())
	<-acceptorDone
	close(accepted)
	for conn := range accepted {
		_ = conn.Close()
	}
}

// TestQUICCloseIsTerminalOnBothSides proves that a close ends both ends: Recv
// reports io.EOF, never a QUIC library type, and Send fails.
// real I/O: opens real QUIC UDP sockets.
func TestQUICCloseIsTerminalOnBothSides(t *testing.T) {
	server, client := dialTestPair(t, 1)
	require.NoError(t, server.Close())
	for range 2 {
		_, err := server.Recv()
		require.Equal(t, io.EOF, err, "a local Close is not a failure")
		_, err = client.Recv()
		require.Equal(t, io.EOF, err, "a peer close must map to io.EOF")
	}
	require.ErrorIs(t, server.Send([]byte("late")), errNotConnected)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, server.WaitClosed(ctx))
	select {
	case <-client.conn.Context().Done():
	case <-ctx.Done():
		t.Fatal("the peer connection did not end")
	}
	require.Equal(t, io.EOF, client.Send([]byte("late")))
	_, err := client.Recv()
	require.Equal(t, io.EOF, err)
}

// real I/O: opens real QUIC UDP sockets.
func TestWaitClosedNeedsClose(t *testing.T) {
	server, _ := dialTestPair(t, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, server.WaitClosed(ctx), context.Canceled)
}

// real I/O: opens real QUIC UDP sockets.
func TestRecvBoundedRefusesLongerMessage(t *testing.T) {
	server, client := dialTestPair(t, 1)
	require.NoError(t, client.Send([]byte("1234")))
	got, err := server.RecvBounded(4)
	require.NoError(t, err)
	require.Equal(t, []byte("1234"), got)
	require.NoError(t, client.Send([]byte("12345")))
	_, err = server.RecvBounded(4)
	require.ErrorIs(t, err, frame.ErrTooLarge)
}

// Send and Recv map every result, so a success must cost nothing.
func TestMapErrorSuccessAllocatesNothing(t *testing.T) {
	var err error
	require.Zero(t, testing.AllocsPerRun(100, func() { err = mapError(nil) }))
	require.NoError(t, err)
}

func TestProbeSkipIsBounded(t *testing.T) {
	message := []byte{0, 0, 0, 1, 'x'}
	for _, test := range []struct {
		probes int
		err    error
	}{{0, nil}, {maxSkippedProbes, nil}, {maxSkippedProbes + 1, frame.ErrZeroLength}} {
		input := append(make([]byte, 4*test.probes), message...)
		framer := frame.NewFramer(bytes.NewReader(input), io.Discard, nil)
		got, err := recvSkippingProbes(framer.Recv)
		require.ErrorIs(t, err, test.err)
		if test.err == nil {
			require.Equal(t, []byte("x"), got)
		}
		require.NoError(t, framer.Close())
	}
}

// The server has the pinned certificate, so only the protocol differs.
// real I/O: opens real QUIC UDP sockets.
func TestDifferentProtocolsDoNotConnect(t *testing.T) {
	addr, fingerprint := dialTestListener(t)
	config := testConfig
	config.Protocol = "test/2"
	_, err := newDialer(addr.String(), config, fingerprint, 10*time.Second).dial(context.Background())
	var transportErr *quicgo.TransportError
	require.ErrorAs(t, err, &transportErr)
	const noApplicationProtocol = 0x100 + 120 // TLS alert as a QUIC error code
	require.EqualValues(t, noApplicationProtocol, transportErr.ErrorCode)
}

func TestConfigRequiresNames(t *testing.T) {
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	for _, test := range []struct {
		config Config
		want   error
	}{
		{Config{ServerName: "test-server"}, errProtocol},
		{Config{Protocol: "test/1"}, errServerName},
	} {
		_, err := listen("", cert, test.config, 4)
		require.ErrorIs(t, err, test.want)
		_, err = newDialer("127.0.0.1:1", test.config, fingerprint, time.Second).dial(context.Background())
		require.ErrorIs(t, err, test.want)
	}
}

// A connection keeps its admission slot until release, and the listener closes
// the connections above the bound.
// real I/O: opens real QUIC UDP sockets.
func TestAdmissionHeldUntilRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("", cert, testConfig, 1)
	require.NoError(t, err)
	defer func() { _ = listener.close() }()
	dialer := newDialer(listener.addr(), testConfig, fingerprint, 10*time.Second)
	dial := func() *Conn {
		conn, err := dialer.dial(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	dial()
	first, err := listener.admitOne(ctx, 10*time.Second)
	require.NoError(t, err)
	defer func() { _ = first.conn.Close() }()

	type result struct {
		admitted admitted
		err      error
	}
	next := make(chan result, 1)
	go func() {
		a, err := listener.admitOne(ctx, 10*time.Second)
		next <- result{a, err}
	}()
	// The refusal can arrive before or after the client opens its stream.
	refused, err := dialer.dial(ctx)
	if err == nil {
		defer func() { _ = refused.Close() }()
		_, err = refused.Recv()
	}
	require.Error(t, err)
	require.NoError(t, ctx.Err())
	require.Empty(t, next, "a connection above the bound must not be admitted")

	first.release()
	first.release() // a second call must not free another slot
	last := dial()
	got := <-next
	require.NoError(t, got.err)
	defer func() { _ = got.admitted.conn.Close() }()
	require.False(t, listener.admit(), "the slot must be held again")
	require.NoError(t, last.Send([]byte("admitted")))
	message, err := got.admitted.conn.Recv()
	require.NoError(t, err)
	require.Equal(t, []byte("admitted"), message)
}

// The bytes on the stream are fixed: applications already deployed must keep
// talking to newer ones. The peer here is a bare QUIC connection.
// real I/O: opens real QUIC UDP sockets.
func TestWireFormat(t *testing.T) {
	const wire = "\x00\x00\x00\x00" + "\x00\x00\x00\x05hello" // probe, message
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)

	t.Run("client", func(t *testing.T) {
		ln, err := quicgo.ListenAddr("127.0.0.1:0", serverTLSConfig(cert, "test/1"), nil)
		require.NoError(t, err)
		defer func() { _ = ln.Close() }()
		client, err := newDialer(ln.Addr().String(), testConfig, fingerprint, 0).dial(ctx)
		require.NoError(t, err)
		defer func() { _ = client.Close() }()
		require.NoError(t, client.Send([]byte("hello")))

		conn, err := ln.Accept(ctx)
		require.NoError(t, err)
		state := conn.ConnectionState().TLS
		require.Equal(t, "test/1", state.NegotiatedProtocol)
		require.Equal(t, "test-server", state.ServerName)
		stream, err := conn.AcceptStream(ctx)
		require.NoError(t, err)
		got := make([]byte, len(wire))
		_, err = io.ReadFull(stream, got)
		require.NoError(t, err)
		require.Equal(t, wire, string(got))
	})

	t.Run("server", func(t *testing.T) {
		listener, err := listen("", cert, testConfig, 0)
		require.NoError(t, err)
		defer func() { _ = listener.close() }()
		conn, err := quicgo.DialAddr(ctx, listener.addr(), clientTLSConfig(testConfig, fingerprint), nil)
		require.NoError(t, err)
		defer func() { _ = conn.CloseWithError(codeClosed, "") }()
		stream, err := conn.OpenStreamSync(ctx)
		require.NoError(t, err)
		_, err = stream.Write([]byte(wire))
		require.NoError(t, err)

		server, err := listener.accept()
		require.NoError(t, err)
		message, err := server.Recv()
		require.NoError(t, err)
		require.Equal(t, []byte("hello"), message)
		defer func() { _ = server.Close() }()
		require.NoError(t, server.Send([]byte("hello")))
		got := make([]byte, len(wire)-4)
		_, err = io.ReadFull(stream, got)
		require.NoError(t, err)
		require.Equal(t, wire[4:], string(got), "the server sends no probe")
	})
}

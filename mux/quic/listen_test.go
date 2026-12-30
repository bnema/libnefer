package quic

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// acceptAny returns the next connection without checking the client.
func acceptAny(l *listener) (*Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	conn, err := l.ln.Accept(ctx)
	if err != nil {
		return nil, err
	}
	return l.openPeer(ctx, conn)
}

// dialSilent connects to server without sending the credentials.
func dialSilent(t *testing.T, ctx context.Context, server *Server, readiness Readiness) *Conn {
	t.Helper()
	fingerprint, err := decodeBootstrapFingerprint(t, readiness)
	require.NoError(t, err)
	conn, err := newDialer(dialTestAddr(t, readiness), testConfig, fingerprint, testDeadline).dial(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// requireExchange sends size bytes each way.
func requireExchange(t *testing.T, a, b *Conn, size int) {
	t.Helper()
	for _, ends := range [][2]*Conn{{a, b}, {b, a}} {
		sent := make(chan error, 1)
		go func() { sent <- ends[0].Send(make([]byte, size)) }()
		got, err := ends[1].Recv()
		require.NoError(t, err)
		require.Len(t, got, size)
		require.NoError(t, <-sent)
	}
}

// More silent clients than slots do not delay the one with the credentials, and
// Accept leaves none of them behind.
// real I/O: opens real QUIC UDP sockets.
func TestSilentClientsDoNotDelayTheClient(t *testing.T) {
	server, readiness := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*testDeadline)
	defer cancel()
	accepted := acceptAsync(server, ctx)
	var silent []*Conn
	for range 2 * defaultMaxPending {
		silent = append(silent, dialSilent(t, ctx, server, readiness))
	}
	start := time.Now()
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, testDeadline)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	peer := awaitAccept(t, accepted)
	require.Less(t, time.Since(start), authBudget, "the client must not wait for the others to time out")
	for _, conn := range silent {
		awaitReadError(t, conn)
	}
	requireExchange(t, client, peer, 1)
}

// real I/O: opens real QUIC UDP sockets.
func TestCloseEndsQueuedConnections(t *testing.T) {
	server, readiness := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	var queued []*Conn
	for range 3 {
		queued = append(queued, dialSilent(t, ctx, server, readiness))
	}
	require.NoError(t, server.Close())
	for _, conn := range queued {
		awaitReadError(t, conn)
	}
}

// real I/O: opens real QUIC UDP sockets.
func TestAcceptAfterClose(t *testing.T) {
	for name, lifetime := range map[string]time.Duration{"valid": time.Minute, "expired": -time.Minute} {
		t.Run(name, func(t *testing.T) {
			server, readiness := newTestServer(t, serverQUICConfig(testConfig, 1), 1, lifetime)
			token, nonce := readiness.Token, readiness.Nonce
			record, _, err := Readiness{Token: token, Nonce: nonce, Fingerprint: readiness.Fingerprint}.decode()
			require.NoError(t, err)
			require.NoError(t, server.Close())
			require.ErrorIs(t, server.consume(record), net.ErrClosed)
			_, err = server.Accept(context.Background())
			require.ErrorIs(t, err, net.ErrClosed)
		})
	}
}

// Close does not wait for the clients being checked, nor for those that wait
// for a slot.
// real I/O: opens real QUIC UDP sockets.
func TestCloseEndsRunningAccepts(t *testing.T) {
	server, readiness := newTestServer(t, serverQUICConfig(testConfig, 1), 1, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	for range 3 {
		dialSilent(t, ctx, server, readiness)
	}
	first, second := acceptAsync(server, ctx), acceptAsync(server, ctx)
	start := time.Now()
	require.NoError(t, server.Close())
	for _, accepted := range []<-chan acceptResult{first, second} {
		result := <-accepted
		require.Nil(t, result.conn)
		require.ErrorIs(t, result.err, net.ErrClosed)
	}
	require.Less(t, time.Since(start), minAdmission)
}

// The server answers nobody else once a client is authenticated, and that
// client outlives the listener: while the refused dial waits, only its own
// keep-alives prevent the idle timeout.
// real I/O: opens real QUIC UDP sockets.
func TestAcceptStopsListening(t *testing.T) {
	config := testConfig
	config.MaxIdleTimeout = 2 * time.Second
	config.KeepAlivePeriod = 200 * time.Millisecond
	server, readiness, err := NewServer(config)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*testDeadline)
	defer cancel()
	accepted := acceptAsync(server, ctx)
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, config, testDeadline)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	peer := awaitAccept(t, accepted)

	refused, err := Dial(ctx, dialTestAddr(t, readiness), readiness, config, 2*config.MaxIdleTimeout)
	var dialErr *DialError
	require.ErrorAs(t, err, &dialErr, "the server must no longer listen")
	require.Nil(t, refused)

	requireExchange(t, client, peer, 4<<20)
	require.NoError(t, server.Close())
	requireExchange(t, client, peer, 4<<20)
}

// The clients that wait for a slot still get one, never more than the bound at
// the same time.
// real I/O: opens real QUIC UDP sockets.
func TestClientsWaitForASlot(t *testing.T) {
	const clients, bound = 5, 2
	server, readiness := newTestServer(t, serverQUICConfig(testConfig, 1), bound, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 2*testDeadline)
	defer cancel()
	for range clients {
		dialSilent(t, ctx, server, readiness)
	}
	var active, checked atomic.Int32
	var exceeded atomic.Bool
	_, err := server.listener.first(ctx, testDeadline, func(clientCtx context.Context, _ *Conn) error {
		if active.Add(1) > bound {
			exceeded.Store(true)
		}
		defer active.Add(-1)
		if checked.Add(1) == clients {
			cancel()
		}
		<-clientCtx.Done()
		return clientCtx.Err()
	})
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, clients, checked.Load(), "every client must be checked")
	require.False(t, exceeded.Load(), "more clients than the bound")
	require.Zero(t, active.Load(), "first must wait for the clients")
}

// A client that has already sent its credentials is not replaced by the silent
// ones queued behind it.
// real I/O: opens real QUIC UDP sockets.
func TestQueuedClientsDoNotReplaceTheClient(t *testing.T) {
	server, readiness := newTestServer(t, serverQUICConfig(testConfig, 1), 1, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, testDeadline)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	for range 4 {
		dialSilent(t, ctx, server, readiness)
	}
	peer := awaitAccept(t, acceptAsync(server, ctx))
	requireExchange(t, client, peer, 1)
}

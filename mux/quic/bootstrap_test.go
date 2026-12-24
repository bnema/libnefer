package quic

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	quicgo "github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"
)

// testDeadline bounds every real loopback QUIC connection wait.
const testDeadline = 10 * time.Second

// startServer mints one real loopback server and returns it with
// its readiness record.
func startServer(t *testing.T) (*Server, Readiness) {
	t.Helper()
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return server, readiness
}

// newTestServer starts a loopback server with explicit QUIC settings, admission
// bound and credential lifetime.
func newTestServer(t *testing.T, conf *quicgo.Config, maxPending int, lifetime time.Duration) (*Server, Readiness) {
	t.Helper()
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listenQUIC("", serverTLSConfig(cert, testConfig.Protocol), conf, maxPending)
	require.NoError(t, err)
	server, readiness, err := newServer(listener, fingerprint, time.Now().Add(lifetime))
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return server, readiness
}

// acceptResult is one Accept outcome delivered from a worker goroutine.
type acceptResult struct {
	conn *Conn
	err  error
}

// acceptAsync accepts one conn from server and delivers the outcome.
func acceptAsync(server *Server, ctx context.Context) <-chan acceptResult {
	out := make(chan acceptResult, 1)
	go func() {
		conn, err := server.Accept(ctx)
		out <- acceptResult{conn: conn, err: err}
	}()
	return out
}

// awaitAccept waits for one successful authenticated conn.
func awaitAccept(t *testing.T, out <-chan acceptResult) *Conn {
	t.Helper()
	select {
	case result := <-out:
		require.NoError(t, result.err)
		require.NotNil(t, result.conn)
		t.Cleanup(func() { _ = result.conn.Close() })
		return result.conn
	case <-time.After(testDeadline):
		t.Fatal("Accept did not return")
		return nil
	}
}

// authenticatedPair establishes one authenticated connection over a real loopback
// QUIC connection and returns its client and peer ends.
func authenticatedPair(t *testing.T) (*Conn, *Conn) {
	t.Helper()
	server, readiness := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	t.Cleanup(cancel)
	accepted := acceptAsync(server, ctx)
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, testDeadline)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	return client, awaitAccept(t, accepted)
}

// awaitReadError proves a conn closed its bounded read: the refused
// or lost conn must return an error instead of yielding data.
func awaitReadError(t *testing.T, conn *Conn) error {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		_, err := conn.RecvBounded(maxAuthRecordSize)
		result <- err
	}()
	select {
	case err := <-result:
		require.Error(t, err)
		return err
	case <-time.After(testDeadline):
		t.Fatal("a closed connection did not fail its bounded read")
		return nil
	}
}

// TestDialAcceptOneAuthenticatedConnection proves an authenticated connection
// carries messages both ways over exactly one client-initiated stream.
// real I/O: opens real QUIC UDP sockets.
func TestDialAcceptOneAuthenticatedConnection(t *testing.T) {
	client, peer := authenticatedPair(t)

	payload := []byte("connection stays exact")
	require.NoError(t, client.Send(payload))
	got, err := peer.RecvBounded(uint64(len(payload)))
	require.NoError(t, err)
	require.Equal(t, payload, got)

	reply := []byte("reply stays exact")
	require.NoError(t, peer.Send(reply))
	echo, err := client.RecvBounded(uint64(len(reply)))
	require.NoError(t, err)
	require.Equal(t, reply, echo)

	require.Equal(t, client.stream.StreamID(), peer.stream.StreamID())
	require.Zero(t, uint64(client.stream.StreamID()), "the first client-initiated bidirectional stream")
}

// TestDialRejectsBadPinWithoutConsumingTheCredential proves an unpinned
// peer is refused before authentication and that no bootstrap secret reaches
// the error, while the one-time credential survives for the legitimate peer.
// real I/O: opens real QUIC UDP sockets.
func TestDialRejectsBadPinWithoutConsumingTheCredential(t *testing.T) {
	server, readiness := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	wrong := readiness
	wrong.Fingerprint = hex.EncodeToString(make([]byte, sha256.Size))
	conn, err := Dial(ctx, dialTestAddr(t, readiness), wrong, testConfig, 5*time.Second)
	var dialErr *DialError
	require.ErrorAs(t, err, &dialErr)
	require.Len(t, dialErr.Attempts, 1)
	require.Nil(t, conn)
	require.NotContains(t, err.Error(), readiness.Token)
	require.NotContains(t, err.Error(), readiness.Nonce)
	require.NotContains(t, err.Error(), readiness.Fingerprint)

	server.mu.Lock()
	require.False(t, server.consumed, "a refused pin must not consume the one-time credential")
	server.mu.Unlock()

	// No conn was admitted: an accept bound to the test deadline expires
	// without handing anything out.
	refusedCtx, stopRefused := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stopRefused()
	result := <-acceptAsync(server, refusedCtx)
	require.Nil(t, result.conn)
	require.Error(t, result.err)

	// The legitimate pin still authenticates exactly one conn.
	accepted := acceptAsync(server, ctx)
	good, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = good.Close() })
	peer := awaitAccept(t, accepted)
	payload := []byte("the legitimate conn admits")
	require.NoError(t, good.Send(payload))
	got, err := peer.RecvBounded(uint64(len(payload)))
	require.NoError(t, err)
	require.Equal(t, payload, got)
}

// TestFailedAuthClosesOnlyThatConnection proves a refused token or nonce
// closes its own conn, hands nothing out, and leaves the one-time
// credential available for the legitimate peer.
// real I/O: opens real QUIC UDP sockets.
func TestFailedAuthClosesOnlyThatConnection(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Readiness)
	}{
		{
			name: "wrong token",
			mutate: func(r *Readiness) {
				r.Token = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xA5}, tokenSize))
			},
		},
		{
			name: "wrong nonce",
			mutate: func(r *Readiness) {
				r.Nonce = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x5A}, nonceSize))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, readiness := startServer(t)
			ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
			defer cancel()

			accepted := acceptAsync(server, ctx)
			bad := readiness
			tt.mutate(&bad)
			refused, err := Dial(ctx, dialTestAddr(t, readiness), bad, testConfig, 5*time.Second)
			require.NoError(t, err, "auth is one-way; the peer learns the refusal from the closed conn")
			t.Cleanup(func() { _ = refused.Close() })
			awaitReadError(t, refused)

			// The credential was not consumed by the failed attempt.
			good, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 5*time.Second)
			require.NoError(t, err)
			t.Cleanup(func() { _ = good.Close() })
			peer := awaitAccept(t, accepted)
			payload := []byte("the legitimate conn admits")
			require.NoError(t, good.Send(payload))
			got, err := peer.RecvBounded(uint64(len(payload)))
			require.NoError(t, err)
			require.Equal(t, payload, got)
		})
	}
}

// TestReplayedReadinessYieldsNoSecondConnection proves the one-time credential
// admits exactly one physical conn: a replay fails closed and never
// disturbs the conn the legitimate peer already owns.
// real I/O: opens real QUIC UDP sockets.
func TestReplayedReadinessYieldsNoSecondConnection(t *testing.T) {
	server, readiness := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	accepted := acceptAsync(server, ctx)
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	peer := awaitAccept(t, accepted)

	replayCtx, stopReplay := context.WithCancel(context.Background())
	defer stopReplay()
	replayedAccept := acceptAsync(server, replayCtx)
	replayed, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = replayed.Close() })
	// The server refuses and closes the replayed conn; only then does the
	// still-waiting accept end.
	awaitReadError(t, replayed)
	stopReplay()

	result := <-replayedAccept
	require.Nil(t, result.conn, "a replayed credential must admit no second conn")
	require.Error(t, result.err)

	// The first conn is untouched by the replay.
	payload := []byte("the original conn survives a replay")
	require.NoError(t, client.Send(payload))
	got, err := peer.RecvBounded(uint64(len(payload)))
	require.NoError(t, err)
	require.Equal(t, payload, got)
}

// TestAcceptRefusesExpiredCredential proves an expired credential admits
// no conn even though the listener is still bound.
// real I/O: opens real QUIC UDP sockets.
func TestAcceptRefusesExpiredCredential(t *testing.T) {
	server, _ := newTestServer(t, serverQUICConfig(testConfig), defaultMaxPending, -time.Minute)
	defer func() { _ = server.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	conn, err := server.Accept(ctx)
	require.Nil(t, conn)
	require.ErrorIs(t, err, errExpired)
}

// TestAuthenticatedConnectionRejectsExtraStream proves the one-stream guard
// stays in force after authentication: a second QUIC stream ends the whole
// connection. The listener admits two streams at the QUIC layer so the guard,
// not flow control, is what enforces the contract.
// real I/O: opens real QUIC UDP sockets.
func TestAuthenticatedConnectionRejectsExtraStream(t *testing.T) {
	conf := serverQUICConfig(testConfig)
	conf.MaxIncomingStreams = 2
	server, readiness := newTestServer(t, conf, defaultMaxPending, credentialLifetime)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	accepted := acceptAsync(server, ctx)
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	peer := awaitAccept(t, accepted)

	payload := []byte("the single stream stays exact")
	require.NoError(t, client.Send(payload))
	got, err := peer.RecvBounded(uint64(len(payload)))
	require.NoError(t, err)
	require.Equal(t, payload, got)

	extra, err := client.conn.OpenStreamSync(ctx)
	require.NoError(t, err, "the second stream is admissible under the explicit limit")
	defer func() { _ = extra.Close() }()
	_, err = extra.Write([]byte("extra stream violation"))
	require.NoError(t, err)

	awaitReadError(t, peer)
	awaitReadError(t, client)
}

// TestNilServerFailsClosed proves a nil server hands out no conn.
func TestNilServerFailsClosed(t *testing.T) {
	var server *Server
	conn, err := server.Accept(context.Background())
	require.ErrorIs(t, err, errNilServer)
	require.Nil(t, conn)
}

// TestSetupCancellationAndConnectionClose proves clean cancellation and
// teardown: a canceled setup context hands out no conn on either role, and
// closing one end unblocks a blocked bounded read on the other.
// real I/O: opens real QUIC UDP sockets.
func TestSetupCancellationAndConnectionClose(t *testing.T) {
	t.Run("canceled dial", func(t *testing.T) {
		_, readiness := startServer(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		conn, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 5*time.Second)
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, conn)
	})

	t.Run("canceled accept", func(t *testing.T) {
		server, _ := startServer(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		conn, err := server.Accept(ctx)
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, conn)
	})

	t.Run("peer close unblocks the bounded read", func(t *testing.T) {
		client, peer := authenticatedPair(t)
		result := make(chan error, 1)
		go func() {
			_, err := peer.RecvBounded(maxAuthRecordSize)
			result <- err
		}()
		require.NoError(t, client.Close())
		select {
		case err := <-result:
			require.Error(t, err)
		case <-time.After(testDeadline):
			t.Fatal("peer close did not unblock the bounded read")
		}
	})
}

// TestErrorsCarryNoSecret proves no error text contains the token or nonce,
// whether the refusal is observed by the dial or by the refused conn's own read.
// real I/O: opens real QUIC UDP sockets.
func TestErrorsCarryNoSecret(t *testing.T) {
	server, readiness := startServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()

	wrongPin := readiness
	wrongPin.Fingerprint = hex.EncodeToString(bytes.Repeat([]byte{0x11}, sha256.Size))
	conn, err := Dial(ctx, dialTestAddr(t, readiness), wrongPin, testConfig, 2*time.Second)
	require.Nil(t, conn)
	require.Error(t, err)
	require.NotContains(t, err.Error(), readiness.Token)
	require.NotContains(t, err.Error(), readiness.Nonce)
	require.NotContains(t, err.Error(), readiness.Fingerprint)

	// A refused credential is observed by the conn's own closed read, whose
	// error must stay equally free of authorization material.
	acceptCtx, stopAccept := context.WithCancel(context.Background())
	defer stopAccept()
	accepted := acceptAsync(server, acceptCtx)
	wrongToken := readiness
	wrongToken.Token = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, tokenSize))
	refused, err := Dial(ctx, dialTestAddr(t, readiness), wrongToken, testConfig, 2*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = refused.Close() })
	readErr := awaitReadError(t, refused)
	require.NotContains(t, readErr.Error(), readiness.Token)
	require.NotContains(t, readErr.Error(), readiness.Nonce)
	stopAccept()

	result := <-accepted
	require.Nil(t, result.conn, "a refused credential admits no conn")
	require.Error(t, result.err)
}

func TestNormalizeSSHAddress(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{raw: "203.0.113.7", want: "203.0.113.7"},
		{raw: "10.1.2.3", want: "10.1.2.3"},
		{raw: "100.64.0.1", want: "100.64.0.1"},
		{raw: "FD00:0:0::1", want: "fd00::1"},
		{raw: "::ffff:192.168.1.2", want: "192.168.1.2"},
		{raw: ""},
		{raw: "host.example"},
		{raw: "203.0.113.7:22"},
		{raw: "fd00::1%eth0"},
		{raw: "127.0.0.1"},
		{raw: "::ffff:127.0.0.1"},
		{raw: "::1"},
		{raw: "0.0.0.0"},
		{raw: "::"},
		{raw: "224.0.0.1"},
		{raw: "ff02::1"},
		{raw: "169.254.1.1"},
		{raw: "fe80::1"},
		{raw: "255.255.255.255"},
	}
	for _, test := range tests {
		require.Equal(t, test.want, NormalizeSSHAddress(test.raw), "input %q", test.raw)
	}
}

// The hint survives the readiness round trip and reaches the dialer only when
// usable, whether it was parsed or built by the caller.
func TestReadinessSSHAddress(t *testing.T) {
	tests := []struct {
		name      string
		hint      string
		parsed    string
		preferred string
	}{
		{name: "absent"},
		{name: "usable", hint: "::ffff:203.0.113.7", parsed: "203.0.113.7", preferred: "203.0.113.7:4433"},
		{name: "usable IPv6", hint: "2001:db8::7", parsed: "2001:db8::7", preferred: "[2001:db8::7]:4433"},
		{name: "invalid", hint: "127.0.0.1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			readiness := Readiness{
				Version:     readinessVersion,
				Port:        4433,
				Token:       base64.StdEncoding.EncodeToString(make([]byte, tokenSize)),
				Nonce:       base64.StdEncoding.EncodeToString(make([]byte, nonceSize)),
				Fingerprint: hex.EncodeToString(make([]byte, sha256.Size)),
				ExpiresAt:   time.Now().Add(credentialLifetime).Unix(),
				SSHAddress:  test.hint,
			}
			line, err := EncodeReadiness(readiness)
			require.NoError(t, err)
			require.Equal(t, test.hint != "", strings.Contains(string(line), `"ssh_address"`))
			parsed, err := ParseReadiness(line)
			require.NoError(t, err)
			require.Equal(t, test.parsed, parsed.SSHAddress)

			dialer := readinessDialer("host:4433", readiness, make([]byte, sha256.Size), testConfig, time.Second)
			got := ""
			if dialer.preferred.IsValid() {
				got = dialer.preferred.String()
			}
			require.Equal(t, test.preferred, got)
		})
	}
}

// dialTestAddr composes the loopback address for the test server's
// published port, mirroring the dialer's target-host resolution.
func dialTestAddr(t *testing.T, readiness Readiness) string {
	t.Helper()
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(readiness.Port))
}

// decodeBootstrapFingerprint decodes the readiness pin for raw
// endpoint dials that bypass the authenticated Dial helper.
func decodeBootstrapFingerprint(t *testing.T, readiness Readiness) ([]byte, error) {
	t.Helper()
	return hex.DecodeString(readiness.Fingerprint)
}

// real I/O: opens real QUIC UDP sockets.
func TestBootstrapRoundTrip(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()

	raw, err := EncodeReadiness(readiness)
	require.NoError(t, err)
	parsed, err := ParseReadiness(append(append([]byte(nil), raw...), '\n'))
	require.NoError(t, err)
	require.Equal(t, readiness.Token, parsed.Token)

	accepted := make(chan *Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := server.Accept(context.Background())
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 10*time.Second)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()

	select {
	case conn := <-accepted:
		defer func() { _ = conn.Close() }()
		payload := []byte("bootstrap session stays exact")
		require.NoError(t, client.Send(payload))
		got, err := conn.Recv()
		require.NoError(t, err)
		require.Equal(t, payload, got)
	case err := <-acceptErr:
		t.Fatalf("bootstrap accept: %v", err)
	case <-ctx.Done():
		t.Fatal("bootstrap accept timed out")
	}
}

// real I/O: opens real QUIC UDP sockets.
func TestBootstrapTokenSingleUse(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	first, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 10*time.Second)
	require.NoError(t, err)
	defer func() { _ = first.Close() }()

	accepted := make(chan *Conn, 1)
	go func() {
		conn, err := server.Accept(context.Background())
		if err == nil {
			accepted <- conn
		}
	}()
	select {
	case conn := <-accepted:
		_ = conn.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("first bootstrap accept timed out")
	}

	// A second dial reuses the consumed token: auth must fail.
	acceptCtx, stopAccept := context.WithCancel(ctx)
	defer stopAccept()
	secondAccept := acceptAsync(server, acceptCtx)
	second, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 10*time.Second)
	require.NoError(t, err)
	defer func() { _ = second.Close() }()
	awaitReadError(t, second)
	stopAccept()
	require.Error(t, (<-secondAccept).err, "consumed bootstrap token was accepted twice")
}

// real I/O: opens real QUIC UDP sockets.
func TestBootstrapWrongTokenFails(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()

	// Wrong but well-formed token: decoding succeeds, auth must fail.
	wrong := make([]byte, tokenSize)
	for i := range wrong {
		wrong[i] = 0xA5
	}
	readiness.Token = base64.StdEncoding.EncodeToString(wrong)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	acceptCtx, stopAccept := context.WithCancel(ctx)
	defer stopAccept()
	accepted := acceptAsync(server, acceptCtx)
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 5*time.Second)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	awaitReadError(t, client)
	stopAccept()
	require.Error(t, (<-accepted).err, "wrong bootstrap token was accepted")
}

// real I/O: starts a QUIC server on a real UDP socket.
func TestBootstrapMalformedReadiness(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()
	raw, err := EncodeReadiness(readiness)
	require.NoError(t, err)

	mutate := func(apply func(*Readiness)) []byte {
		cloned := readiness
		apply(&cloned)
		mutated, err := json.Marshal(cloned)
		require.NoError(t, err)
		return mutated
	}

	for _, line := range [][]byte{
		nil,
		{},
		[]byte("not json"),
		[]byte("{}"),
		make([]byte, maxReadinessSize+1),
		// Wrong schema version.
		mutate(func(r *Readiness) { r.Version = readinessVersion + 1 }),
		// Non-port address values.
		mutate(func(r *Readiness) { r.Port = 0 }),
		mutate(func(r *Readiness) { r.Port = 65536 }),
		// Malformed token/nonce encodings.
		mutate(func(r *Readiness) { r.Token = "00" }),
		mutate(func(r *Readiness) { r.Nonce = "not-base64!!" }),
		// Expiry in the past and implausibly far in the future.
		mutate(func(r *Readiness) { r.ExpiresAt = time.Now().Add(-10 * time.Minute).Unix() }),
		mutate(func(r *Readiness) { r.ExpiresAt = time.Now().Add(10 * time.Minute).Unix() }),
	} {
		_, err := ParseReadiness(line)
		require.Error(t, err)
		require.NotContains(t, err.Error(), readiness.Token)
		require.NotContains(t, err.Error(), readiness.Nonce)
	}

	// The minted record itself parses.
	_, err = ParseReadiness(append(append([]byte(nil), raw...), '\n'))
	require.NoError(t, err)
}

// TestBootstrapConcurrentTokenUse proves the token is consumed exactly
// once: two simultaneous valid dials admit at most one session.
// real I/O: opens real QUIC UDP sockets.
func TestBootstrapConcurrentTokenUse(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	acceptCtx, stopAccept := context.WithCancel(ctx)
	defer stopAccept()
	addr := dialTestAddr(t, readiness)
	const racers = 2
	accepted := make(chan *Conn, racers)
	var wg sync.WaitGroup
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := server.Accept(acceptCtx)
			if err == nil {
				accepted <- conn
			}
		}()
	}
	dialed := make(chan *Conn, racers)
	var dialWg sync.WaitGroup
	for range racers {
		dialWg.Add(1)
		go func() {
			defer dialWg.Done()
			client, err := Dial(ctx, addr, readiness, testConfig, 10*time.Second)
			if err == nil {
				dialed <- client
			}
		}()
	}
	// The first admitted session stops the other Accept: a consumed
	// token can never admit again, so waiting for expiry is pointless.
	first := <-accepted
	stopAccept()
	wg.Wait()
	close(accepted)
	count := 1
	_ = first.Close()
	for conn := range accepted {
		count++
		_ = conn.Close()
	}
	require.Equal(t, 1, count, "exactly one concurrent token use must succeed")
	dialWg.Wait()
	close(dialed)
	for client := range dialed {
		_ = client.Close()
	}
}

// TestBootstrapOversizedAuthRecordFails proves an unauthenticated peer
// cannot force a large pre-auth allocation: the bounded auth record is
// rejected before JSON parsing. The dial bypasses Dial's auth send and
// emits the oversized record directly on the single stream.
// real I/O: opens real QUIC UDP sockets.
func TestBootstrapOversizedAuthRecordFails(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	acceptCtx, stopAccept := context.WithCancel(ctx)
	defer stopAccept()
	accepted := acceptAsync(server, acceptCtx)
	fingerprint, err := decodeBootstrapFingerprint(t, readiness)
	require.NoError(t, err)
	raw, err := newDialer(dialTestAddr(t, readiness), testConfig, fingerprint, 5*time.Second).dial(ctx)
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()
	over := bytes.Repeat([]byte("x"), maxAuthRecordSize+1)
	require.NoError(t, raw.Send(over))
	// The server must close the failed auth without admitting a session.
	awaitReadError(t, raw)
	stopAccept()
	require.Error(t, (<-accepted).err, "oversized auth record was accepted")
}

// TestBootstrapListenerIsRemotelyReachable proves the production listener
// binds the wildcard rather than loopback and serves both address families,
// so the remote SSH peer that resolved the target host can dial it directly.
// real I/O: opens real QUIC UDP sockets.
func TestBootstrapListenerIsRemotelyReachable(t *testing.T) {
	dialWildcard := func(t *testing.T, host string) {
		t.Helper()
		server, readiness, err := NewServer(testConfig)
		require.NoError(t, err)
		defer func() { _ = server.Close() }()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		accepted := make(chan *Conn, 1)
		acceptErr := make(chan error, 1)
		go func() {
			conn, err := server.Accept(ctx)
			if err != nil {
				acceptErr <- err
				return
			}
			accepted <- conn
		}()
		addr := net.JoinHostPort(host, strconv.Itoa(readiness.Port))
		client, err := Dial(ctx, addr, readiness, testConfig, 5*time.Second)
		require.NoError(t, err)
		defer func() { _ = client.Close() }()
		select {
		case conn := <-accepted:
			_ = conn.Close()
		case err := <-acceptErr:
			t.Fatalf("accept over %s: %v", host, err)
		case <-time.After(10 * time.Second):
			t.Fatalf("accept over %s timed out", host)
		}
	}

	server, _, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()
	host, _, err := net.SplitHostPort(server.listener.addr())
	require.NoError(t, err)
	ip := net.ParseIP(host)
	require.NotNil(t, ip, "listener address %q has no IP host", server.listener.addr())
	require.True(t, ip.IsUnspecified(), "bootstrap listener must bind the wildcard, got %s", server.listener.addr())
	require.False(t, ip.IsLoopback())

	t.Run("ipv4", func(t *testing.T) { dialWildcard(t, "127.0.0.1") })
	t.Run("ipv6", func(t *testing.T) {
		if ip.To4() != nil {
			t.Skip("listener bound IPv4-only")
		}
		probe, err := net.Listen("tcp", "[::1]:0")
		if err != nil {
			t.Skip("IPv6 loopback unavailable")
		}
		_ = probe.Close()
		dialWildcard(t, "::1")
	})
}

// TestBootstrapAdmissionHeldThroughAuthentication proves an unauthenticated
// connection keeps its admission slot: the bound must count peers parked in
// authentication, not only connections whose stream contract completed.
// real I/O: opens real QUIC UDP sockets.
func TestBootstrapAdmissionHeldThroughAuthentication(t *testing.T) {
	server, readiness := newTestServer(t, serverQUICConfig(testConfig), 1, time.Minute)
	defer func() { _ = server.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		_, _ = server.Accept(ctx)
	}()
	fingerprint, err := decodeBootstrapFingerprint(t, readiness)
	require.NoError(t, err)
	// The raw dial sends only the dial probe: the connection stays
	// unauthenticated and must hold the single admission slot.
	client, err := newDialer(dialTestAddr(t, readiness), testConfig, fingerprint, 5*time.Second).dial(ctx)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	pollUntil(t, 3*time.Second, func() bool {
		server.listener.pendingMu.Lock()
		defer server.listener.pendingMu.Unlock()
		return server.listener.pending == 1
	})
	cancel()
	<-acceptDone
}

// TestBootstrapOversizedAuthHeaderRejectedBeforePayload proves the 512-byte
// auth framing limit is enforced on the length prefix: a peer advertising a
// huge frame and never sending its body is rejected promptly instead of
// forcing a large pre-auth allocation and stalling until the auth deadline.
// real I/O: opens real QUIC UDP sockets.
func TestBootstrapOversizedAuthHeaderRejectedBeforePayload(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()
	accepted := make(chan *Conn, 1)
	go func() {
		conn, err := server.Accept(context.Background())
		if err == nil {
			accepted <- conn
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fingerprint, err := decodeBootstrapFingerprint(t, readiness)
	require.NoError(t, err)
	raw, err := newDialer(dialTestAddr(t, readiness), testConfig, fingerprint, 5*time.Second).dial(ctx)
	require.NoError(t, err)
	defer func() { _ = raw.Close() }()
	// Advertise a 1 MiB auth frame and never send its body: only the
	// four-byte length prefix exists on the wire.
	_, err = raw.stream.Write(binary.BigEndian.AppendUint32(nil, 1<<20))
	require.NoError(t, err)
	start := time.Now()
	_, err = raw.Recv()
	require.Error(t, err)
	require.Less(t, time.Since(start), 2*time.Second,
		"oversized auth header must be rejected before the payload is read")
	select {
	case conn := <-accepted:
		_ = conn.Close()
		t.Fatal("oversized auth header admitted a session")
	default:
	}
}

// TestBootstrapConsumeIsExpiryGuardedAndAtomic proves the verifier
// comparison, the locked expiry recheck, and one-time token consumption.
// real I/O: opens real QUIC UDP sockets.
func TestBootstrapConsumeIsExpiryGuardedAndAtomic(t *testing.T) {
	server, readiness := newTestServer(t, serverQUICConfig(testConfig), 1, time.Minute)
	defer func() { _ = server.Close() }()
	token, err := base64.StdEncoding.DecodeString(readiness.Token)
	require.NoError(t, err)
	nonce, err := base64.StdEncoding.DecodeString(readiness.Nonce)
	require.NoError(t, err)
	record := authRecord{Token: token, Nonce: nonce}

	wrong := append([]byte(nil), token...)
	wrong[0] ^= 0xFF
	require.ErrorIs(t, server.consume(authRecord{Token: wrong, Nonce: nonce}), errAuth)
	require.False(t, server.consumed)

	require.NoError(t, server.consume(record))
	require.True(t, server.consumed)
	require.ErrorIs(t, server.consume(record), errConsumed)

	// Expiry is rechecked under the consumption lock: a valid record that
	// raced the credential lifetime can never authenticate after expiry.
	server.consumed = false
	server.expires = time.Now().Add(-time.Millisecond)
	require.ErrorIs(t, server.consume(record), errExpired)
	require.False(t, server.consumed)
}

// TestBootstrapServerStoresVerifierOnly proves the server keeps a digest of
// the credential rather than the reusable secret itself.
// real I/O: opens real QUIC UDP sockets.
func TestBootstrapServerStoresVerifierOnly(t *testing.T) {
	server, readiness, err := NewServer(testConfig)
	require.NoError(t, err)
	defer func() { _ = server.Close() }()
	token, err := base64.StdEncoding.DecodeString(readiness.Token)
	require.NoError(t, err)
	tokenSum := sha256.Sum256(token)
	require.Equal(t, tokenSum[:], server.tokenHash)
	require.NotEqual(t, token, server.tokenHash)
	nonce, err := base64.StdEncoding.DecodeString(readiness.Nonce)
	require.NoError(t, err)
	nonceSum := sha256.Sum256(nonce)
	require.Equal(t, nonceSum[:], server.nonceHash)
}

// TestSendAuthRecordJoinsBlockedSendBeforeErase proves Dial's timeout path
// closes the connection and joins the blocked send goroutine before returning:
// the caller's deferred record erase can never race the sender. The join is
// asserted directly and the payload is erased afterwards, so a missing join is
// both a test failure and a race-detector report.
func TestSendAuthRecordJoinsBlockedSendBeforeErase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closed := make(chan struct{})
		sendDone := make(chan struct{})
		send := func(message []byte) error {
			defer close(sendDone)
			<-closed
			// Read before completing: erasing before joining races this access.
			var seen byte
			for _, value := range message {
				seen ^= value
			}
			_ = seen
			return io.EOF
		}
		closeConn := func() error { close(closed); return nil }
		record := []byte("one-time-bootstrap-token-and-nonce")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()

		err := sendAuthRecord(ctx, send, closeConn, record)
		require.ErrorIs(t, err, errAuth)
		require.ErrorIs(t, err, context.DeadlineExceeded)

		select {
		case <-sendDone:
		default:
			t.Fatal("sendAuthRecord returned while the send goroutine was still running")
		}
		clear(record)
	})
}

// A client that opens its stream and sends nothing is disconnected, and the
// next one is served.
// real I/O: opens real QUIC UDP sockets.
func TestStalledAuthenticationIsBounded(t *testing.T) {
	server, readiness := newTestServer(t, serverQUICConfig(testConfig), 1, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 2*testDeadline)
	defer cancel()
	accepted := acceptAsync(server, ctx)
	fingerprint, err := decodeBootstrapFingerprint(t, readiness)
	require.NoError(t, err)
	stalled, err := newDialer(dialTestAddr(t, readiness), testConfig, fingerprint, testDeadline).dial(ctx)
	require.NoError(t, err)
	defer func() { _ = stalled.Close() }()
	awaitReadError(t, stalled)

	good, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, testDeadline)
	require.NoError(t, err)
	defer func() { _ = good.Close() }()
	awaitAccept(t, accepted)
}

func TestCredentialsRequireConfigNames(t *testing.T) {
	_, readiness := startServer(t)
	for _, test := range []struct {
		config Config
		want   error
	}{
		{Config{ServerName: "test-server"}, errProtocol},
		{Config{Protocol: "test/1"}, errServerName},
	} {
		_, _, err := NewServer(test.config)
		require.ErrorIs(t, err, test.want)
		_, err = Dial(context.Background(), dialTestAddr(t, readiness), readiness, test.config, time.Second)
		require.ErrorIs(t, err, test.want)
	}
}

func TestReadReadiness(t *testing.T) {
	_, readiness := startServer(t)
	line, err := EncodeReadiness(readiness)
	require.NoError(t, err)

	got, err := ReadReadiness(context.Background(), strings.NewReader(string(line)+"\nmore"))
	require.NoError(t, err)
	require.Equal(t, readiness, got)

	for _, input := range []string{"", string(line), strings.Repeat("x", maxReadinessSize+1) + "\n", string(line[1:]) + "\n"} {
		_, err := ReadReadiness(context.Background(), strings.NewReader(input))
		require.ErrorIs(t, err, errMalformed)
		require.NotContains(t, err.Error(), readiness.Token)
	}

	silent, w := io.Pipe()
	defer func() { _ = w.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ReadReadiness(ctx, silent)
	require.ErrorIs(t, err, context.Canceled)
}

// The bytes below were produced by vev at commit 7c1bcc64. Programs already deployed depend on them: they must not
// change.
const (
	goldenToken     = "//79/Pv6+fj39vX08/Lx8O/u7ezr6uno5+bl5OPi4eA="
	goldenNonce     = "f359fHt6eXh3dnV0c3JxcA=="
	goldenPin       = "1f1e1d1c1b1a191817161514131211100f0e0d0c0b0a09080706050403020100"
	goldenReadiness = `{"version":1,"port":4433,"token":"//79/Pv6+fj39vX08/Lx8O/u7ezr6uno5+bl5OPi4eA=","nonce":"f359fHt6eXh3dnV0c3JxcA==","fingerprint":"1f1e1d1c1b1a191817161514131211100f0e0d0c0b0a09080706050403020100","expires_at":1766520000`
	goldenAuth      = `{"token":"//79/Pv6+fj39vX08/Lx8O/u7ezr6uno5+bl5OPi4eA=","nonce":"f359fHt6eXh3dnV0c3JxcA=="}`
)

func TestReadinessLineGolden(t *testing.T) {
	readiness := Readiness{Version: 1, Port: 4433, Token: goldenToken, Nonce: goldenNonce, Fingerprint: goldenPin, ExpiresAt: 1766520000}
	line, err := EncodeReadiness(readiness)
	require.NoError(t, err)
	require.Equal(t, goldenReadiness+`}`, string(line))

	readiness.SSHAddress = "2001:db8::7"
	line, err = EncodeReadiness(readiness)
	require.NoError(t, err)
	require.Equal(t, goldenReadiness+`,"ssh_address":"2001:db8::7"}`, string(line))
}

// real I/O: opens real QUIC UDP sockets.
func TestAuthRecordGolden(t *testing.T) {
	server, readiness := startServer(t)
	readiness.Token, readiness.Nonce = goldenToken, goldenNonce
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	client, err := Dial(ctx, dialTestAddr(t, readiness), readiness, testConfig, 0)
	require.NoError(t, err)
	defer func() { _ = client.Close() }()
	peer, err := server.listener.accept()
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()
	record, err := peer.Recv()
	require.NoError(t, err)
	require.Equal(t, goldenAuth, string(record))
}

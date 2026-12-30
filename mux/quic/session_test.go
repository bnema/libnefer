package quic

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// startSessionServer returns a server of config with its readiness.
func startSessionServer(t *testing.T, config Config) (*SessionServer, Readiness) {
	t.Helper()
	server, readiness, err := NewSessionServer(config)
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	return server, readiness
}

type sessionResult struct {
	session *Session
	err     error
}

func acceptSession(ctx context.Context, server *SessionServer) <-chan sessionResult {
	out := make(chan sessionResult, 1)
	go func() {
		session, err := server.Accept(ctx)
		out <- sessionResult{session, err}
	}()
	return out
}

// sessionPair returns the two ends of a session over loopback.
func sessionPair(t *testing.T, config Config) (client, server *Session) {
	t.Helper()
	listening, readiness := startSessionServer(t, config)
	accepted := acceptSession(t.Context(), listening)
	client, err := DialSession(t.Context(), dialTestAddr(t, readiness), readiness, config, testDeadline)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	result := <-accepted
	require.NoError(t, result.err)
	t.Cleanup(func() { _ = result.session.Close() })
	return client, result.session
}

// streamPair opens a stream, whose first byte is "x".
func streamPair(t *testing.T, client, server *Session) (near, far *Stream) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	near, err := client.OpenStream(ctx)
	require.NoError(t, err)
	_, err = near.Write([]byte("x"))
	require.NoError(t, err)
	far, err = server.AcceptStream(ctx)
	require.NoError(t, err)
	first := make([]byte, 1)
	_, err = io.ReadFull(far, first)
	require.NoError(t, err)
	require.Equal(t, "x", string(first), "no stream but those of the client is accepted")
	return near, far
}

// real I/O: opens real QUIC UDP sockets.
func TestSessionStreams(t *testing.T) {
	client, server := sessionPair(t, testConfig)
	var exchanges sync.WaitGroup
	for i := range 20 {
		near, far := streamPair(t, client, server)
		question, answer := bytes.Repeat([]byte{byte(i)}, 1<<20), bytes.Repeat([]byte{byte(i + 100)}, 1<<20)
		// Each side ends its way, and still reads the other.
		exchanges.Go(func() {
			_, _ = near.Write(question)
			_ = near.Close()
		})
		exchanges.Go(func() {
			got, err := io.ReadAll(far)
			if err != nil || !bytes.Equal(got, question) {
				t.Errorf("question %d: %d bytes, %v", i, len(got), err)
			}
			_, _ = far.Write(answer)
			_ = far.Close()
		})
		exchanges.Go(func() {
			got, err := io.ReadAll(near)
			if err != nil || !bytes.Equal(got, answer) {
				t.Errorf("answer %d: %d bytes, %v", i, len(got), err)
			}
		})
	}
	exchanges.Wait()
}

// Four streams that nobody reads leave room for another one.
// real I/O: opens real QUIC UDP sockets.
func TestSessionStreamsDoNotWaitForEachOther(t *testing.T) {
	client, server := sessionPair(t, testConfig)
	near, far := streamPair(t, client, server)
	much := make([]byte, 8<<20) // more than the window of a stream
	for range 4 {
		_, stuck := streamPair(t, client, server)
		require.NoError(t, stuck.SetWriteDeadline(time.Now().Add(300*time.Millisecond)))
		_, err := stuck.Write(much)
		require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	}

	_, err := far.Write([]byte("hello"))
	require.NoError(t, err)
	got := make([]byte, 5)
	require.NoError(t, near.SetReadDeadline(time.Now().Add(testDeadline)))
	_, err = io.ReadFull(near, got)
	require.NoError(t, err)
	require.Equal(t, "hello", string(got))
}

// real I/O: opens real QUIC UDP sockets.
func TestSessionLimitsItsStreams(t *testing.T) {
	for _, most := range []int{1, 2} {
		config := testConfig
		config.MaxStreams = most
		client, server := sessionPair(t, config)
		near, far := streamPair(t, client, server)
		for range most - 1 {
			streamPair(t, client, server)
		}
		for range 3 {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			_, err := client.OpenStream(ctx)
			cancel()
			require.ErrorIs(t, err, context.DeadlineExceeded)

			// Once both ways of one have ended, another one opens.
			require.NoError(t, near.Close())
			require.NoError(t, far.Close())
			near.CancelRead()
			far.CancelRead()
			near, far = streamPair(t, client, server)
		}
	}
}

// The end of a stream is not that of the session.
// real I/O: opens real QUIC UDP sockets.
func TestSessionOutlivesItsStreams(t *testing.T) {
	client, server := sessionPair(t, testConfig)
	near, far := streamPair(t, client, server)
	near.CancelRead()
	select {
	case <-far.stream.Context().Done(): // it knows
	case <-time.After(testDeadline):
		t.Fatal("the stream goes on")
	}
	_, err := far.Write([]byte("x"))
	require.ErrorIs(t, err, io.ErrClosedPipe)
	require.ErrorIs(t, far.Close(), io.ErrClosedPipe)

	near, _ = streamPair(t, client, server)
	require.NoError(t, near.Close())
	_, err = near.Write([]byte("x"))
	require.ErrorIs(t, err, io.ErrClosedPipe)
	require.NotErrorIs(t, err, ErrLost)
	streamPair(t, client, server)
}

// real I/O: opens real QUIC UDP sockets.
func TestSessionEnds(t *testing.T) {
	client, server := sessionPair(t, testConfig)
	_, far := streamPair(t, client, server)
	require.NoError(t, client.Close())
	for _, end := range []*Session{client, server} {
		select {
		case <-end.Done():
		case <-time.After(testDeadline):
			t.Fatal("the session goes on")
		}
		_, err := end.AcceptStream(t.Context())
		require.ErrorIs(t, err, net.ErrClosed)
	}
	// The end of a session is not that of a stream.
	_, err := far.Read(make([]byte, 1))
	require.ErrorIs(t, err, net.ErrClosed)
	require.NotErrorIs(t, err, io.EOF)
}

// real I/O: opens real QUIC UDP sockets.
func TestSessionLost(t *testing.T) {
	config := testConfig
	config.MaxIdleTimeout = 500 * time.Millisecond
	listening, readiness := startSessionServer(t, config)
	forward := newForwarder(t, dialTestAddr(t, readiness))
	accepted := acceptSession(t.Context(), listening)
	client, err := DialSession(t.Context(), forward.addr(), readiness, config, testDeadline)
	require.NoError(t, err)
	result := <-accepted
	require.NoError(t, result.err)
	near, far := streamPair(t, client, result.session)
	forward.cut()
	for _, stream := range []*Stream{near, far} {
		_, err := stream.Read(make([]byte, 1))
		require.ErrorIs(t, err, ErrLost)
	}
}

// forwarder passes the packets of one client to a server until cut.
type forwarder struct {
	client, server *net.UDPConn
	running        sync.WaitGroup
}

func newForwarder(t *testing.T, server string) *forwarder {
	t.Helper()
	near, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	addr, err := net.ResolveUDPAddr("udp", server)
	require.NoError(t, err)
	far, err := net.DialUDP("udp", nil, addr)
	require.NoError(t, err)
	f := &forwarder{client: near, server: far}
	t.Cleanup(f.cut)
	from := make(chan *net.UDPAddr, 1)
	f.running.Go(func() {
		defer close(from)
		b := make([]byte, 2048)
		for first := true; ; first = false {
			n, addr, err := near.ReadFromUDP(b)
			if err != nil {
				return
			}
			if first {
				from <- addr
			}
			_, _ = far.Write(b[:n])
		}
	})
	f.running.Go(func() {
		to := <-from // nil when it was cut before
		b := make([]byte, 2048)
		for {
			n, err := far.Read(b)
			if err != nil {
				return
			}
			_, _ = near.WriteToUDP(b[:n], to)
		}
	})
	return f
}

func (f *forwarder) addr() string { return f.client.LocalAddr().String() }

func (f *forwarder) cut() {
	_, _ = f.client.Close(), f.server.Close()
	f.running.Wait()
}

// real I/O: opens real QUIC UDP sockets.
func TestDialSessionRefused(t *testing.T) {
	server, readiness := startSessionServer(t, testConfig)
	ctx, cancel := context.WithCancel(t.Context())
	accepted := acceptSession(ctx, server)
	defer func() { cancel(); <-accepted }()
	wrong := readiness
	wrong.Token = readiness.Nonce + readiness.Nonce // of another size
	_, err := DialSession(ctx, dialTestAddr(t, readiness), wrong, testConfig, testDeadline)
	require.ErrorIs(t, err, ErrMalformed)

	_, other := startSessionServer(t, testConfig)
	wrong.Token = other.Token
	_, err = DialSession(ctx, dialTestAddr(t, readiness), wrong, testConfig, testDeadline)
	require.ErrorIs(t, err, ErrRefused)

	wrong = readiness
	wrong.Fingerprint = other.Fingerprint
	_, err = DialSession(ctx, dialTestAddr(t, readiness), wrong, testConfig, testDeadline)
	var failed *DialError
	require.ErrorAs(t, err, &failed)
	require.NotContains(t, err.Error(), readiness.Token)

	bad := testConfig
	for _, streams := range []int{-1, maxStreams + 1} {
		bad.MaxStreams = streams
		_, err = DialSession(ctx, dialTestAddr(t, readiness), readiness, bad, testDeadline)
		require.ErrorIs(t, err, errMaxStreams)
	}
}

// A dial that ends while the server is silent about the credentials has no session.
// real I/O: opens real QUIC UDP sockets.
func TestDialSessionWithoutAnAnswer(t *testing.T) {
	server, readiness := startServer(t) // it never answers
	accepted := acceptAsync(server, t.Context())
	_, err := DialSession(t.Context(), dialTestAddr(t, readiness), readiness, testConfig, 500*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	awaitAccept(t, accepted)
}

// real I/O: opens real QUIC UDP sockets.
func TestDialSessionPrefersAnAddressThatAnswers(t *testing.T) {
	silent, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = silent.Close() }()
	server, readiness := startSessionServer(t, testConfig)
	accepted := acceptSession(t.Context(), server)
	record, pin, err := readiness.decode()
	require.NoError(t, err)
	d := newDialer(dialTestAddr(t, readiness), testConfig, pin, testDeadline)
	d.streams = true
	d.preferred = silent.LocalAddr().(*net.UDPAddr).AddrPort()
	ctx, cancel := context.WithTimeout(t.Context(), testDeadline)
	defer cancel()
	conn, err := d.race(ctx)
	require.NoError(t, err)
	defer conn.abort("over")
	require.NoError(t, introduce(ctx, conn, record))
	require.NoError(t, (<-accepted).err)
}

// raced is a race over fake addresses, 0 being the preferred one. took says how
// long each takes to fail.
func raced(t *testing.T, resolution time.Duration, resolved error, took ...time.Duration) (starts []time.Duration, err error) {
	t.Helper()
	addr := func(i int) *net.UDPAddr { return &net.UDPAddr{IP: net.IPv4(192, 0, 2, byte(i)), Port: 1} }
	d := newDialer("host:1", testConfig, make([]byte, 32), 0)
	d.preferred = addr(0).AddrPort()
	d.resolve = func(context.Context, string) ([]*net.UDPAddr, error) {
		time.Sleep(resolution)
		if resolved != nil {
			return nil, resolved
		}
		all := []*net.UDPAddr{addr(0)} // again
		for i := 1; i < len(took); i++ {
			all = append(all, addr(i))
		}
		return all, nil
	}
	start := time.Now()
	starts = make([]time.Duration, len(took))
	_, err = d.raceWith(t.Context(), func(_ context.Context, a *net.UDPAddr) (*Conn, error) {
		i := int(a.IP.To4()[3])
		starts[i] = time.Since(start)
		time.Sleep(took[i])
		return nil, errAnswer
	})
	return starts, err
}

func TestRaceOfAddresses(t *testing.T) {
	const ms = time.Millisecond
	for name, tt := range map[string]struct {
		resolution time.Duration
		resolved   error
		starts     []time.Duration
		tried      []string
	}{
		"quick name": {0, nil, []time.Duration{0, 250 * ms, 500 * ms}, []string{"192.0.2.0:1", "192.0.2.1:1", "192.0.2.2:1"}},
		"slow name":  {400 * ms, nil, []time.Duration{0, 400 * ms, 650 * ms}, []string{"192.0.2.0:1", "192.0.2.1:1", "192.0.2.2:1"}},
		"no name":    {0, errMaxStreams, []time.Duration{0, 0, 0}, []string{"192.0.2.0:1", "host:1"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The first one is the last to fail.
				starts, err := raced(t, tt.resolution, tt.resolved, 5*time.Second, time.Second, 0)
				require.Equal(t, tt.starts, starts)
				var failed *DialError
				require.ErrorAs(t, err, &failed)
				require.Equal(t, tt.tried, failed.Addresses())
			})
		})
	}
}

// The preferred address does not wait for the others to be known.
func TestRaceEndsWithTheFirstAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDialer("host:1", testConfig, make([]byte, 32), 0)
		d.preferred = netip.MustParseAddrPort("192.0.2.0:1")
		d.resolve = func(ctx context.Context, _ string) ([]*net.UDPAddr, error) {
			<-ctx.Done()
			return []*net.UDPAddr{{IP: net.IPv4(192, 0, 2, 1), Port: 1}}, nil
		}
		answer := new(Conn)
		dials := 0
		got, err := d.raceWith(t.Context(), func(context.Context, *net.UDPAddr) (*Conn, error) {
			dials++
			return answer, nil
		})
		require.NoError(t, err)
		require.Same(t, answer, got)
		require.Equal(t, 1, dials)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = d.raceWith(ctx, func(context.Context, *net.UDPAddr) (*Conn, error) { panic("it is over") })
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestConfigPorts(t *testing.T) {
	config := testConfig
	for _, ports := range [][2]int{{0, 1}, {2, 1}, {-1, 2}, {1, 65536}} {
		config.FirstPort, config.LastPort = ports[0], ports[1]
		require.ErrorIs(t, config.Validate(), errPorts)
	}
	config.FirstPort, config.LastPort = 1, 65535
	require.NoError(t, config.Validate())
}

// real I/O: opens real QUIC UDP sockets.
func TestServerPorts(t *testing.T) {
	config := testConfig
	_, first := startSessionServer(t, config)
	config.FirstPort, config.LastPort = first.Port, first.Port
	_, _, err := NewSessionServer(config)
	require.ErrorContains(t, err, "no free port")

	config.LastPort = min(first.Port+20, 65535)
	config.FirstPort = config.LastPort - 20
	_, second := startSessionServer(t, config)
	require.NotEqual(t, first.Port, second.Port)
	require.GreaterOrEqual(t, second.Port, config.FirstPort)
	require.LessOrEqual(t, second.Port, config.LastPort)
}

// real I/O: opens a real UDP socket.
func TestRoamingConnKeepsTheOtherErrors(t *testing.T) {
	addr := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}
	conn, err := listenUDPFor(addr)
	require.NoError(t, err)
	conn.roams.Store(true)
	require.NoError(t, conn.Close())
	_, _, err = conn.WriteMsgUDP([]byte("x"), nil, addr)
	require.ErrorIs(t, err, net.ErrClosed)
	require.True(t, networkAway(&net.OpError{Err: os.NewSyscallError("sendmsg", syscall.ENETUNREACH)}))
	require.False(t, networkAway(&net.OpError{Err: os.NewSyscallError("sendmsg", syscall.EMSGSIZE)}))
}

// real I/O: opens real QUIC UDP sockets.
func TestDialSessionBlocked(t *testing.T) {
	silent, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer func() { _ = silent.Close() }()
	_, readiness := startSessionServer(t, testConfig)
	_, err = DialSession(t.Context(), silent.LocalAddr().String(), readiness, testConfig, 300*time.Millisecond)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	var failed *DialError
	require.ErrorAs(t, err, &failed)
	require.Len(t, failed.Attempts, 1)
}

package quic

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	quicgo "github.com/quic-go/quic-go"
	"github.com/stretchr/testify/require"
)

// dialTestListener serves loopback QUIC with a fresh certificate.
func dialTestListener(t *testing.T) (netip.AddrPort, []byte) {
	t.Helper()
	cert, fingerprint, err := generateCert(testConfig.ServerName)
	require.NoError(t, err)
	listener, err := listen("127.0.0.1:0", cert, testConfig, 4, 1)
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := acceptAny(listener)
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = conn.Close() })
		}
	}()
	t.Cleanup(func() {
		_ = listener.close()
		<-done
	})
	return netip.MustParseAddrPort(listener.addr()), fingerprint
}

// Failing candidates are listeners with a foreign certificate: the pin rejects
// them at once, so no case waits for a dial budget.
// real I/O: opens real QUIC UDP sockets.
func TestDialPreferredAddress(t *testing.T) {
	good, fingerprint := dialTestListener(t)
	wrong, _ := dialTestListener(t)
	otherWrong, _ := dialTestListener(t)
	errResolve := errors.New("no such host")
	const name = "alias:4433"

	tests := []struct {
		name       string
		preferred  netip.AddrPort
		resolved   []netip.AddrPort
		resolveErr error
		resolves   int
		attempts   []string // nil: the dial succeeds
	}{
		{name: "preferred succeeds without resolving", preferred: good, resolveErr: errResolve},
		{name: "preferred fails, resolved succeeds", preferred: wrong, resolved: []netip.AddrPort{good}, resolves: 1},
		{
			name: "all fail, preferred retried if resolved again", preferred: wrong,
			resolved: []netip.AddrPort{otherWrong, wrong}, resolves: 1,
			attempts: []string{wrong.String(), otherWrong.String(), wrong.String()},
		},
		{
			name: "resolution fails after preferred", preferred: wrong, resolveErr: errResolve, resolves: 1,
			attempts: []string{wrong.String(), name},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dialer := newDialer(name, testConfig, fingerprint, 10*time.Second)
			dialer.preferred = test.preferred
			resolves := 0
			dialer.resolve = func(context.Context, string) ([]*net.UDPAddr, error) {
				resolves++
				var addrs []*net.UDPAddr
				for _, addr := range test.resolved {
					addrs = append(addrs, net.UDPAddrFromAddrPort(addr))
				}
				return addrs, test.resolveErr
			}

			conn, err := dialer.dial(context.Background())
			require.Equal(t, test.resolves, resolves)
			if test.attempts == nil {
				require.NoError(t, err)
				require.NoError(t, conn.Close())
				return
			}
			var dialErr *DialError
			require.ErrorAs(t, err, &dialErr)
			var tried []string
			for _, attempt := range dialErr.Attempts {
				tried = append(tried, attempt.Addr)
				require.Contains(t, err.Error(), attempt.Addr)
			}
			require.Equal(t, test.attempts, tried)
			var transportErr *quicgo.TransportError
			require.ErrorAs(t, dialErr.Attempts[0].Err, &transportErr)
			if test.resolveErr != nil {
				require.ErrorIs(t, err, test.resolveErr)
			} else {
				require.ErrorAs(t, err, &transportErr)
			}
		})
	}
}

// The preferred address is a loopback UDP socket that is bound and never
// answers, so only the preferred budget can end that attempt in time: quic-go's
// handshake idle timeout (30s here) outlasts the whole 10s dial, and without the
// cap nothing is left for the fallback. The 200ms budget keeps the test short
// and leaves the fallback nearly the whole deadline on a loaded machine.
// real I/O: opens real UDP sockets at the adapter edge.
func TestDialPreferredAddressIsCapped(t *testing.T) {
	good, fingerprint := dialTestListener(t)
	silent, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = silent.Close() })

	config := testConfig
	config.HandshakeIdleTimeout = 30 * time.Second
	dialer := newDialer(good.String(), config, fingerprint, 10*time.Second)
	require.Equal(t, preferredDialBudget, dialer.preferredBudget)
	dialer.preferred = netip.MustParseAddrPort(silent.LocalAddr().String())
	dialer.preferredBudget = 200 * time.Millisecond

	conn, err := dialer.dial(context.Background())
	require.NoError(t, err)
	require.NoError(t, conn.Close())
}

func TestDialErrorCauses(t *testing.T) {
	dnsErr := &net.DNSError{Err: "no such host", Name: "alias"}
	tests := []struct {
		name        string
		interrupted error
	}{
		{name: "expired attempt budget is hidden"},
		{name: "interrupting context is kept", interrupted: context.Canceled},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := &DialError{
				Attempts: []DialAttempt{
					{Addr: "192.0.2.1:1", Err: context.DeadlineExceeded},
					{Addr: "alias:1", Err: dnsErr},
				},
				interrupted: test.interrupted,
			}
			require.NotErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorIs(t, err, dnsErr)
			require.Equal(t, test.interrupted != nil, errors.Is(err, context.Canceled))
		})
	}
}

func TestDialErrorIsBounded(t *testing.T) {
	err := &DialError{}
	for range 100 {
		err.Attempts = append(err.Attempts, DialAttempt{Addr: strings.Repeat("a", 10_000), Err: errors.New(strings.Repeat("x", 10_000))})
	}
	require.Less(t, len(err.Error()), 4<<10)
	require.Len(t, err.Addresses(), dialErrorMaxListed)
	for _, address := range err.Addresses() {
		require.LessOrEqual(t, len(address), dialErrorMaxCause+len("..."))
	}
}

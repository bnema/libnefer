package quic

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	quicgo "github.com/quic-go/quic-go"
)

const (
	defaultDialTimeout = 15 * time.Second
	// preferredDialBudget bounds the attempt at the preferred address, so that
	// an unreachable one (NAT, SSH jump host) leaves most of the timeout to the
	// resolved addresses.
	preferredDialBudget = 3 * time.Second
)

// DialAttempt is one address a failed dial tried. Addr is an IP and port, or
// the configured host and port when resolving it failed.
type DialAttempt struct {
	Addr string
	Err  error
}

// DialError reports a failed dial with every address tried, in order. It never
// contains a secret, because it is built before authentication, nor text chosen
// by the peer.
type DialError struct {
	Attempts []DialAttempt
	// interrupted is the context error that ended the dial, if any.
	interrupted error
}

// Bounds of the DialError message.
const (
	dialErrorMaxListed = 8
	dialErrorMaxCause  = 200
)

func (e *DialError) Error() string {
	var message strings.Builder
	message.WriteString("quic: dial failed")
	addresses := e.Addresses()
	for i, address := range addresses {
		separator := "; "
		if i == 0 {
			separator = ": "
		}
		fmt.Fprintf(&message, "%s%s: %s", separator, address, bounded(fmt.Sprint(e.Attempts[i].Err)))
	}
	if more := len(e.Attempts) - len(addresses); more > 0 {
		fmt.Fprintf(&message, "; %d more", more)
	}
	if len(e.Attempts) == 0 && e.interrupted != nil {
		message.WriteString(": " + e.interrupted.Error())
	}
	return message.String()
}

// Addresses lists the tried addresses in order, bounded in number and length
// like the error message.
func (e *DialError) Addresses() []string {
	addresses := make([]string, 0, min(len(e.Attempts), dialErrorMaxListed))
	for _, attempt := range e.Attempts[:cap(addresses)] {
		addresses = append(addresses, bounded(attempt.Addr))
	}
	return addresses
}

// Unwrap exposes the last attempt's error and the context error that ended the
// dial. Earlier causes are deliberately hidden: an expired per-attempt budget
// would otherwise make the whole dial match context.DeadlineExceeded, and be
// reported as a timeout, when a later attempt failed for another reason.
func (e *DialError) Unwrap() []error {
	causes := make([]error, 0, 2)
	if last := len(e.Attempts) - 1; last >= 0 {
		causes = append(causes, e.Attempts[last].Err)
	}
	if e.interrupted != nil {
		causes = append(causes, e.interrupted)
	}
	return causes
}

func bounded(text string) string {
	if len(text) <= dialErrorMaxCause {
		return text
	}
	return strings.ToValidUTF8(text[:dialErrorMaxCause], "") + "..."
}

// dialer opens a connection to a server known by its certificate fingerprint.
type dialer struct {
	addr        string
	config      Config
	fingerprint []byte
	timeout     time.Duration
	// resolve finds the addresses of addr. Tests replace it.
	resolve func(ctx context.Context, addr string) ([]*net.UDPAddr, error)
	// preferred, when valid, is dialed before addr is resolved.
	preferred netip.AddrPort
	// preferredBudget bounds the attempt at preferred.
	preferredBudget time.Duration
	// streams is set for a Session.
	streams bool
}

// newDialer prepares a dial to addr. timeout bounds the whole dial: name
// resolution, every address tried and the opening of the stream. Zero selects
// defaultDialTimeout.
func newDialer(addr string, config Config, fingerprint []byte, timeout time.Duration) dialer {
	if timeout == 0 {
		timeout = defaultDialTimeout
	}
	return dialer{
		addr:            addr,
		config:          config,
		fingerprint:     slices.Clone(fingerprint),
		timeout:         timeout,
		resolve:         resolveAddrs,
		preferredBudget: preferredDialBudget,
	}
}

// validate reports a dialer that cannot work.
func (d dialer) validate() error {
	if err := d.config.Validate(); err != nil {
		return err
	}
	if len(d.fingerprint) != sha256.Size {
		return errFingerprint
	}
	if d.addr == "" {
		return errors.New("quic: empty dial address")
	}
	if d.timeout < 0 {
		return errors.New("quic: negative dial timeout")
	}
	return nil
}

// dial tries the preferred address, then each resolved one, until a server with
// the right fingerprint answers. If none does, it returns a *DialError.
func (d dialer) dial(ctx context.Context) (*Conn, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()

	var attempts []DialAttempt
	fail := func() (*Conn, error) {
		return nil, &DialError{Attempts: attempts, interrupted: ctx.Err()}
	}

	if d.preferred.IsValid() {
		addr := net.UDPAddrFromAddrPort(d.preferred)
		conn, err := d.attempt(ctx, addr, d.preferredBudget)
		if err == nil {
			return conn, nil
		}
		attempts = append(attempts, DialAttempt{Addr: addr.String(), Err: err})
		if ctx.Err() != nil {
			return fail()
		}
	}

	addrs, err := d.resolve(ctx, d.addr)
	if err != nil {
		attempts = append(attempts, DialAttempt{Addr: d.addr, Err: err})
		return fail()
	}
	for i, addr := range addrs {
		if ctx.Err() != nil {
			break
		}
		// Share the remaining time between the remaining addresses, so that a
		// silent one does not use it all. The last one gets what is left.
		budget := time.Duration(0)
		if remaining := len(addrs) - i; remaining > 1 {
			if deadline, ok := ctx.Deadline(); ok {
				budget = max(0, time.Until(deadline)/time.Duration(remaining))
			}
		}
		conn, err := d.attempt(ctx, addr, budget)
		if err == nil {
			return conn, nil
		}
		attempts = append(attempts, DialAttempt{Addr: addr.String(), Err: err})
	}
	return fail()
}

// attempt connects to one address and opens the stream. A positive budget
// bounds the connection. A failure releases everything, and its error holds no
// text from the peer.
func (d dialer) attempt(ctx context.Context, addr *net.UDPAddr, budget time.Duration) (*Conn, error) {
	packetConn, err := listenUDPFor(addr)
	if err != nil {
		return nil, err
	}
	conn, err := d.connect(ctx, packetConn, addr, budget)
	if err != nil {
		_ = packetConn.Close()
		return nil, withoutPeerText(err)
	}
	stream, err := openStream(ctx, conn)
	if err != nil {
		_ = conn.CloseWithError(codeReset, "dial failed")
		_ = packetConn.Close()
		return nil, withoutPeerText(err)
	}
	packetConn.roams.Store(d.streams)
	return newConn(conn, stream, packetConn, d.streams), nil
}

func (d dialer) connect(ctx context.Context, packetConn net.PacketConn, addr net.Addr, budget time.Duration) (*quicgo.Conn, error) {
	if budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	return quicgo.Dial(ctx, packetConn, addr, clientTLSConfig(d.config, d.fingerprint), clientQUICConfig(d.config, d.streams))
}

// openStream opens the single stream and sends the dial probe. The server sees
// the stream only once it carries data, so the probe is an empty frame, which
// the receiver skips.
func openStream(ctx context.Context, conn *quicgo.Conn) (*quicgo.Stream, error) {
	if conn.ConnectionState().Used0RTT {
		return nil, errors.New("quic: 0-RTT resumption refused")
	}
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := stream.Write([]byte{0, 0, 0, 0}); err != nil {
		return nil, err
	}
	return stream, nil
}

// listenUDPFor binds a local socket of the address family of remote.
func listenUDPFor(remote *net.UDPAddr) (*roamingConn, error) {
	local := &net.UDPAddr{IP: net.IPv6unspecified}
	if remote.IP.To4() != nil {
		local.IP = net.IPv4zero
	}
	conn, err := net.ListenUDP("udp", local)
	if err != nil {
		return nil, err
	}
	return &roamingConn{UDPConn: conn}, nil
}

// resolveAddrs returns the address of a literal IP, or every distinct address
// of a host name.
func resolveAddrs(ctx context.Context, addr string) ([]*net.UDPAddr, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("quic: invalid dial address %q: %w", addr, err)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum <= 0 || portNum > 65535 {
		return nil, fmt.Errorf("quic: invalid dial port %q", port)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return []*net.UDPAddr{udpAddr(ip, portNum)}, nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	addrs := make([]*net.UDPAddr, 0, len(ips))
	seen := make(map[netip.Addr]struct{}, len(ips))
	for _, ip := range ips {
		ip = ip.Unmap()
		if _, ok := seen[ip]; ok {
			continue
		}
		seen[ip] = struct{}{}
		addrs = append(addrs, udpAddr(ip, portNum))
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("quic: no addresses for host %q", host)
	}
	return addrs, nil
}

// udpAddr keeps the zone of ip, which a link-local address needs.
func udpAddr(ip netip.Addr, port int) *net.UDPAddr {
	return net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip.Unmap(), uint16(port)))
}

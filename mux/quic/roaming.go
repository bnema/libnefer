package quic

import (
	"errors"
	"net"
	"sync/atomic"
	"syscall"
)

// roamingConn is the socket of a client. Once roams is set, it takes a network that
// is away for one that loses packets: quic-go would end the connection at the
// first packet that the system refuses, as between two Wi-Fi networks. The
// socket is bound to no address, so it goes on from that of the next network,
// which the server follows. One that stays away ends the connection by its idle
// timeout.
type roamingConn struct {
	*net.UDPConn
	roams atomic.Bool
}

// WriteMsgUDP is what quic-go writes with.
func (c *roamingConn) WriteMsgUDP(b, oob []byte, addr *net.UDPAddr) (n, oobn int, err error) {
	n, oobn, err = c.UDPConn.WriteMsgUDP(b, oob, addr)
	if err != nil && c.roams.Load() && networkAway(err) {
		return len(b), len(oob), nil
	}
	return n, oobn, err
}

// networkAway reports the error of a machine without a way to the peer for now,
// or whose firewall holds it, as that of a VPN between two servers.
func networkAway(err error) bool {
	for _, away := range []syscall.Errno{syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ENETDOWN, syscall.EADDRNOTAVAIL, syscall.EPERM} {
		if errors.Is(err, away) {
			return true
		}
	}
	return false
}

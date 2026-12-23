//go:build !linux && !darwin

package unixsock

import "net"

// verifySameUser fails closed on a platform or build without a
// same-user credential check wired into this package. A private
// socket never admits an unverified peer: a caller sees ErrUnsupported
// rather than a same-user result inferred from filesystem permissions or an
// X11-style trust assumption.
func verifySameUser(*net.UnixConn) error {
	return ErrUnsupported
}

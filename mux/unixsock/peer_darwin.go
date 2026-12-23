//go:build darwin

package unixsock

import (
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// verifySameUser returns nil only when the peer at the other end of an
// AF_UNIX connection is the current effective user, as reported by the kernel
// through LOCAL_PEERCRED. A socket whose credentials cannot be read is refused.
func verifySameUser(conn *net.UnixConn) error {
	if conn == nil {
		return ErrPeerRejected
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPeerRejected, err)
	}
	var credential *unix.Xucred
	var controlErr error
	if err := raw.Control(func(fd uintptr) {
		credential, controlErr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return fmt.Errorf("%w: %v", ErrPeerRejected, err)
	}
	if controlErr != nil {
		return fmt.Errorf("%w: %v", ErrPeerRejected, controlErr)
	}
	if credential == nil {
		return ErrPeerRejected
	}
	if uid := uint32(os.Geteuid()); uid != credential.Uid {
		return fmt.Errorf("%w: peer uid %d, want %d", ErrPeerRejected, credential.Uid, uid)
	}
	return nil
}

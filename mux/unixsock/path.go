// Package unixsock provides private Unix sockets between processes of one user.
// Its connections are plain ones: wrap them with frame.NewFramer to exchange
// messages.
package unixsock

import (
	"errors"
	"fmt"
	"path/filepath"
)

// MaxPathLen is the worst-case AF_UNIX pathname length observed across the
// supported platforms (BSD/macOS 103 < Linux 107). A path longer than this is
// refused on every platform, so a path that binds on Linux can never be
// silently truncated on macOS.
const MaxPathLen = 103

// Sentinels. They are typed so a caller can classify a path, ownership,
// platform, or peer-credential outcome without matching on message text.
var (
	// ErrPath reports an invalid caller-supplied socket path: empty, relative,
	// unclean, too long, containing a NUL, or naming a connection that is not a
	// Unix socket.
	ErrPath = errors.New("unixsock: invalid socket path")
	// ErrForeignPath reports a socket path that already exists and is not a
	// socket. It is refused without removing the caller's file.
	ErrForeignPath = errors.New("unixsock: socket path exists and is not a socket")
	// ErrInUse reports a socket path already served by a live owner (a
	// dial-probe against it succeeded).
	ErrInUse = errors.New("unixsock: socket is already in use")
	// ErrUnsupported reports a same-user peer-credential check on a platform or
	// build that has none. It fails closed: an unverified peer is never
	// admitted.
	ErrUnsupported = errors.New("unixsock: same-user peer credential verification is unsupported on this platform")
	// ErrPeerRejected reports a connected AF_UNIX peer whose kernel credentials
	// are not the current effective user, or could not be read.
	ErrPeerRejected = errors.New("unixsock: peer failed same-user credential verification")
)

// ValidatePath refuses a path that cannot be a portable private socket
// endpoint: it must be absolute, already cleaned, within MaxPathLen, free of
// NUL, and name a real base. Refusals match ErrPath.
func ValidatePath(path string) error {
	if path == "" || !filepath.IsAbs(path) {
		return fmt.Errorf("%w: path must be absolute", ErrPath)
	}
	if filepath.Clean(path) != path || path == string(filepath.Separator) {
		return fmt.Errorf("%w: path must be cleaned", ErrPath)
	}
	base := filepath.Base(path)
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return fmt.Errorf("%w: invalid base name", ErrPath)
	}
	if len(path) > MaxPathLen {
		return fmt.Errorf("%w: path exceeds %d bytes", ErrPath, MaxPathLen)
	}
	for i := 0; i < len(path); i++ {
		if path[i] == 0 {
			return fmt.Errorf("%w: path contains a NUL", ErrPath)
		}
	}
	return nil
}

package unixsock

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
)

// staleRecoveryAttempts bounds the bind/probe/remove/rebind loop that recovers
// from a socket file whose owner died without unlinking it. A racing owner can
// rebind between our liveness probe and our removal, in which case we leave its
// socket alone and retry; the bound keeps a pathological race from spinning.
const staleRecoveryAttempts = 3

// Bind binds and listens on path, recovering race-safely from a stale socket
// file left behind by an owner that died without unlinking it. A socket still
// served by a live peer is reported as ErrInUse. A path that exists and is not
// a socket is refused with ErrForeignPath without being removed, so a caller's
// foreign file is never unlinked.
//
// Bind does not validate the path, create directories, or change the socket's
// mode, and it does not verify peers: the caller owns all of that (Listen does
// it). The returned listener keeps Go's default of unlinking the socket file on
// Close. Bind creates the lock file path + ".lock" and leaves it in place.
//
// The recovery is race-safe: the socket file's inode is observed before the
// liveness probe and compared with the inode at removal time, so a socket a
// racing owner rebound in that window is never unlinked. When the inode
// changed, the bind is retried (and typically reports the racing owner live)
// instead of removing it.
func Bind(path string) (*net.UnixListener, error) {
	// A socket file exists before its owner calls listen(2), and a dial in
	// that gap is refused exactly like a dial to a dead socket. Serialize
	// bind and stale recovery on a sibling lock so no contender can mistake
	// another's half-bound socket for a stale one and unlink it.
	unlock, err := lockSocketPath(path)
	if err != nil {
		return nil, err
	}
	defer unlock()
	for attempt := 0; attempt < staleRecoveryAttempts; attempt++ {
		ln, err := bindUnix(path)
		if err == nil {
			return ln, nil
		}
		if !errors.Is(err, syscall.EADDRINUSE) {
			return nil, err
		}

		before, statErr := os.Lstat(path)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue // a racing owner removed it; retry the bind
			}
			return nil, fmt.Errorf("unixsock: inspecting socket %s: %w", path, statErr)
		}
		if before.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%w: %s", ErrForeignPath, path)
		}

		if probeErr := probeLiveOwner(path); probeErr != nil {
			return nil, probeErr
		}

		current, statErr := os.Lstat(path)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue // a racing owner removed it; retry the bind
			}
			return nil, fmt.Errorf("unixsock: inspecting socket %s: %w", path, statErr)
		}
		if !os.SameFile(before, current) {
			// A racing owner rebound the path after the probe said the old
			// socket was dead. Never unlink its live socket; retry the bind,
			// which will observe the new owner.
			continue
		}

		// The inode is still the stale one the probe found dead. Remove it and
		// retry the bind. A racing owner that binds between this removal and the
		// next bind simply wins; the next bind reports it live.
		if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
			return nil, fmt.Errorf("unixsock: removing stale socket %s: %w", path, rmErr)
		}
	}

	// Every attempt observed a live owner (or a racing owner kept winning).
	return nil, ErrInUse
}

// lockSocketPath takes an exclusive flock on path + ".lock" and returns its
// release. The lock file is owner-only and never removed, so every contender
// locks the same inode.
func lockSocketPath(path string) (func(), error) {
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("unixsock: opening socket lock for %s: %w", path, err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("unixsock: locking socket %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}

// bindUnix binds and listens on path.
func bindUnix(path string) (*net.UnixListener, error) {
	addr, err := net.ResolveUnixAddr("unix", path)
	if err != nil {
		return nil, err
	}
	return net.ListenUnix("unix", addr)
}

// probeLiveOwner dial-probes path to distinguish a stale socket file from one
// actively served. It returns nil if the socket looks stale (safe to unlink and
// retry), or ErrInUse if a peer accepted the dial or is too busy to.
func probeLiveOwner(path string) error {
	conn, err := net.Dial("unix", path)
	if err != nil {
		if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
			return nil // stale: nobody home
		}
		if errors.Is(err, syscall.EAGAIN) {
			return ErrInUse // alive, but its accept backlog is full
		}
		return fmt.Errorf("unixsock: probing socket %s: %w", path, err)
	}
	_ = conn.Close()
	return ErrInUse
}

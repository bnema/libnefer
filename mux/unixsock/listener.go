package unixsock

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"

	"bnema.dev/libnefer/mux/safedir"
)

// Both ends of a connection are authenticated before they are handed out.
// Listener and Dial verify the connected AF_UNIX peer from the kernel's own
// peer credentials, not from filesystem permissions or an X11-style "the
// directory is private so the peer is trusted" assumption. On a platform or
// build without a same-user peer-credential check they fail closed: the
// connection is refused rather than admitting an unverified peer.

// socketMode is the owner-only permission a bound socket is tightened to after
// bind.
const socketMode = 0o600

// PeerVerifier checks one connected AF_UNIX peer's kernel credentials. It
// returns nil only for a peer proven to be the current effective user. It is a
// function type so a caller (or test) can inject an observable refusal without
// root; SameUser returns the platform default.
type PeerVerifier func(*net.UnixConn) error

// SameUser returns this build's default same-user peer verifier: kernel peer
// credentials on Linux (SO_PEERCRED) and darwin (LOCAL_PEERCRED), or a
// fail-closed ErrUnsupported refusal elsewhere.
func SameUser() PeerVerifier { return verifySameUser }

// Listener accepts verified peers on one private Unix socket.
type Listener struct {
	ln     *net.UnixListener
	path   string
	file   os.FileInfo
	verify PeerVerifier

	closeOnce sync.Once
	closeErr  error
}

// Listen binds a private socket at exactly path. Accept verifies each peer with
// verify before handing it out; a nil verify means SameUser().
//
// path must satisfy ValidatePath. Listen creates or validates the parent
// directory as owner-only 0700 (safedir.EnsurePrivate), refuses a path that
// already exists and is not a socket without removing it (ErrForeignPath),
// recovers race-safely from a stale socket left by a dead owner, and tightens
// the bound socket to 0600. A live owner already bound at path is reported as
// ErrInUse.
func Listen(path string, verify PeerVerifier) (*Listener, error) {
	if err := ValidatePath(path); err != nil {
		return nil, err
	}
	if verify == nil {
		verify = SameUser()
	}
	if err := safedir.EnsurePrivate(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("unixsock: securing socket directory: %w", err)
	}
	if err := inspectSocketPath(path); err != nil {
		return nil, err
	}

	ln, err := Bind(path)
	if err != nil {
		return nil, fmt.Errorf("unixsock: listen on %s: %w", path, err)
	}
	// The listener must never unlink a pathname it did not create. A caller may
	// replace the path after bind; Close preserves that replacement.
	ln.SetUnlinkOnClose(false)

	cleanup := func(cause error) (*Listener, error) {
		_ = ln.Close()
		return nil, cause
	}
	if err := os.Chmod(path, socketMode); err != nil {
		return cleanup(fmt.Errorf("unixsock: securing socket %s: %w", path, err))
	}
	info, err := os.Lstat(path)
	if err != nil {
		return cleanup(fmt.Errorf("unixsock: stat socket %s: %w", path, err))
	}
	if info.Mode()&os.ModeSocket == 0 {
		return cleanup(fmt.Errorf("%w: %s", ErrForeignPath, path))
	}
	return &Listener{ln: ln, path: path, file: info, verify: verify}, nil
}

// Accept waits for the next connection on the bound socket. Before handing it
// out it verifies the peer; a refused peer is closed and the refusal returned,
// so an unverified connection is never admitted. Such a refusal from SameUser
// matches ErrPeerRejected (ErrUnsupported on a platform without the check) and
// leaves the listener usable, so a serving loop should continue on
// ErrPeerRejected. Accept fails once the listener is closed (Close unblocks it).
func (l *Listener) Accept() (*net.UnixConn, error) {
	conn, err := l.ln.AcceptUnix()
	if err != nil {
		return nil, err
	}
	if err := l.verify(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// Addr returns the bound filesystem path.
func (l *Listener) Addr() string { return l.path }

// Close removes the socket only if the pathname still names the inode this
// listener created, then stops accepting, unblocking a blocked Accept. A caller
// replacement is preserved. Close is idempotent and concurrent-safe.
func (l *Listener) Close() error {
	if l == nil {
		return nil
	}
	l.closeOnce.Do(func() {
		// Remove before closing. While the listener is open a contender's probe
		// succeeds and it gets ErrInUse, so it cannot take the path over
		// between the inode check and the removal. Closing first would let a
		// successor recover the dead socket and bind its own in that window,
		// which the removal would then unlink.
		removeErr := removeSocket(l.path, l.file)
		l.closeErr = errors.Join(removeErr, l.ln.Close())
	})
	return l.closeErr
}

// Dial connects to the socket at exactly path. The peer is verified with verify
// before the connection is returned; a nil verify means SameUser(). A refused
// peer's connection is closed.
//
// A dial failure (nothing bound, or a stale path) is wrapped, so cancellation
// and deadline errors remain matchable with errors.Is.
func Dial(ctx context.Context, path string, verify PeerVerifier) (*net.UnixConn, error) {
	if err := ValidatePath(path); err != nil {
		return nil, err
	}
	if verify == nil {
		verify = SameUser()
	}
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("unixsock: dial %s: %w", path, err)
	}
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("%w: %s is not a Unix connection", ErrPath, path)
	}
	if err := verify(unixConn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return unixConn, nil
}

// inspectSocketPath refuses an existing path that is not a socket before any
// bind or liveness probe, so a caller's regular file, directory, or symlink is
// never mistaken for a stale endpoint and never removed.
func inspectSocketPath(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("unixsock: inspecting socket %s: %w", path, err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("%w: %s", ErrForeignPath, path)
	}
	return nil
}

// removeSocket removes path only when it still names expected, so a socket a
// caller replaced during Close is preserved.
func removeSocket(path string, expected os.FileInfo) error {
	if expected == nil {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !os.SameFile(info, expected) {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

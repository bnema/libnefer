package unixsock_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

// shortRoot returns a temporary directory short enough for socket paths to fit
// the AF_UNIX pathname limit, unlike t.TempDir.
func shortRoot(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "u")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(root)) })
	return root
}

// socketPath returns a socket path whose parent does not exist yet.
func socketPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(shortRoot(t), "d", "s.sock")
	require.LessOrEqual(t, len(path), unixsock.MaxPathLen)
	return path
}

// createStaleSocket leaves a socket file at path with nobody listening behind
// it, simulating an owner that died without unlinking its socket.
func createStaleSocket(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	dead, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	dead.SetUnlinkOnClose(false)
	require.NoError(t, dead.Close())
	_, err = os.Lstat(path)
	require.NoError(t, err)
}

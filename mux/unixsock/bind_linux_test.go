package unixsock_test

import (
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

// A live owner that stopped accepting refuses new connections once its backlog
// is full. It still owns the path.
func TestBindBusyOwner(t *testing.T) {
	path := filepath.Join(shortRoot(t), "s.sock")
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Close(fd) })
	require.NoError(t, syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}))
	require.NoError(t, syscall.Listen(fd, 0))
	for {
		conn, err := net.Dial("unix", path)
		if err != nil {
			require.ErrorIs(t, err, syscall.EAGAIN)
			break
		}
		t.Cleanup(func() { _ = conn.Close() })
	}

	ln, err := unixsock.Bind(path)
	require.ErrorIs(t, err, unixsock.ErrInUse)
	require.Nil(t, ln)
	_, err = os.Lstat(path)
	require.NoError(t, err)
}

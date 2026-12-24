package unixsock_test

import (
	"fmt"
	"net"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

// An address that is in use and has no file looks like a socket removed between
// the bind and its inspection: Bind retries, then reports it in use. A Linux
// abstract address stays in that state.
func TestBindInUseWithoutFile(t *testing.T) {
	t.Chdir(t.TempDir()) // the lock file is relative to the address
	path := fmt.Sprintf("@nefer-unixsock-%d", os.Getpid())
	owner, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	defer func() { _ = owner.Close() }()

	ln, err := unixsock.Bind(path)
	require.ErrorIs(t, err, unixsock.ErrInUse)
	require.Nil(t, ln)
}

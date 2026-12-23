package unixsock_test

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

// TestCloseHandoverKeepsSuccessorSocket races Close against a successor taking
// the path over: whatever the interleaving, the closing listener must never
// remove the successor's socket.
func TestCloseHandoverKeepsSuccessorSocket(t *testing.T) {
	const handovers = 3000
	path := socketPath(t)
	ln := mustListen(t, path, allow)

	for i := range handovers {
		var wg sync.WaitGroup
		var closeErr error
		old := ln
		wg.Go(func() { closeErr = old.Close() })

		next, err := unixsock.Listen(path, allow)
		for errors.Is(err, unixsock.ErrInUse) {
			runtime.Gosched() // let Close run when there is a single CPU
			next, err = unixsock.Listen(path, allow)
		}
		wg.Wait()
		require.NoError(t, closeErr, "handover %d", i)
		require.NoError(t, err, "handover %d", i)
		t.Cleanup(func() { _ = next.Close() })
		ln = next

		client, err := unixsock.Dial(context.Background(), path, allow)
		require.NoError(t, err, "handover %d", i)
		server, err := ln.Accept()
		require.NoError(t, err, "handover %d", i)
		require.NoError(t, client.Close())
		require.NoError(t, server.Close())
	}
}

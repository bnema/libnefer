//go:build linux || darwin

package unixsock_test

import (
	"context"
	"io"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

func TestSameUserRoundTrip(t *testing.T) {
	for name, verify := range map[string]unixsock.PeerVerifier{"nil": nil, "SameUser": unixsock.SameUser()} {
		t.Run(name, func(t *testing.T) {
			path := socketPath(t)
			ln := mustListen(t, path, verify)
			client, err := unixsock.Dial(context.Background(), path, verify)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			server, err := ln.Accept()
			require.NoError(t, err)
			t.Cleanup(func() { _ = server.Close() })

			for _, pair := range [][2]*net.UnixConn{{client, server}, {server, client}} {
				_, err := pair[0].Write([]byte("exact bytes"))
				require.NoError(t, err)
				got := make([]byte, len("exact bytes"))
				_, err = io.ReadFull(pair[1], got)
				require.NoError(t, err)
				assert.Equal(t, "exact bytes", string(got))
			}
		})
	}
}

func TestSameUserRefusesNilConn(t *testing.T) {
	assert.ErrorIs(t, unixsock.SameUser()(nil), unixsock.ErrPeerRejected)
}

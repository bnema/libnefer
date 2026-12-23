//go:build !linux && !darwin

package unixsock_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

// TestFailsClosedWithoutPeerCredentialCheck proves a build without a same-user
// credential check admits no peer on either end.
func TestFailsClosedWithoutPeerCredentialCheck(t *testing.T) {
	path := socketPath(t)
	ln := mustListen(t, path, nil)

	client, err := unixsock.Dial(context.Background(), path, nil)
	assert.ErrorIs(t, err, unixsock.ErrUnsupported)
	assert.Nil(t, client)

	server, err := ln.Accept()
	require.ErrorIs(t, err, unixsock.ErrUnsupported)
	assert.Nil(t, server)
}

package controltest

import (
	"bufio"
	"net"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A connection accepted while the server closes is dropped, not served.
func TestAcceptAfterClose(t *testing.T) {
	path := filepath.Join(shortTempDir(t, "late"), "s")
	ln, err := net.Listen("unix", path)
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	s := &Server{ln: ln, done: make(chan struct{})}
	close(s.done)
	c, err := net.Dial("unix", path) // queued until accept runs
	require.NoError(t, err)
	defer func() { _ = c.Close() }()

	s.wg.Add(1)
	s.accept()
	_, err = c.Read(make([]byte, 1))
	assert.Error(t, err, "the server closed the connection")
}

func TestStreamPeerGoneBetweenLines(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	s := &Server{streams: []StreamConn{{Reply: []byte(`{"id":1,"ok":true}`), Lines: [][]byte{[]byte(`{}`)}}}}
	read := make(chan error, 1)
	go func() {
		_, err := bufio.NewReader(client).ReadString('\n') // the reply only
		_ = client.Close()
		read <- err
	}()
	assert.False(t, s.serveStream(server, bufio.NewReader(server), incoming{}))
	require.NoError(t, <-read)
}

package unixsock_test

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

// allow and reject are injected verifiers, so these tests do not depend on the
// platform's peer-credential support.
func allow(*net.UnixConn) error  { return nil }
func reject(*net.UnixConn) error { return unixsock.ErrPeerRejected }

func mustListen(t *testing.T, path string, verify unixsock.PeerVerifier) *unixsock.Listener {
	t.Helper()
	ln, err := unixsock.Listen(path, verify)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

// assertPeerClosed proves the other end of conn was closed.
func assertPeerClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err := conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, io.EOF)
}

func TestListenCreatesOwnerOnlyParentAndSocket(t *testing.T) {
	path := socketPath(t)
	ln := mustListen(t, path, nil)
	assert.Equal(t, path, ln.Addr())

	dir, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dir.Mode().Perm())

	sock, err := os.Lstat(path)
	require.NoError(t, err)
	assert.NotZero(t, sock.Mode()&os.ModeSocket)
	assert.Equal(t, os.FileMode(0o600), sock.Mode().Perm())
}

func TestListenAndDialRefuseInvalidPath(t *testing.T) {
	for _, path := range []string{"", "s.sock", "/tmp/a/../s.sock", "/"} {
		ln, err := unixsock.Listen(path, nil)
		assert.ErrorIs(t, err, unixsock.ErrPath, "Listen(%q)", path)
		assert.Nil(t, ln)
		conn, err := unixsock.Dial(context.Background(), path, nil)
		assert.ErrorIs(t, err, unixsock.ErrPath, "Dial(%q)", path)
		assert.Nil(t, conn)
	}
}

func TestListenRefusesHostileParent(t *testing.T) {
	path := socketPath(t)
	dir := filepath.Dir(path)
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o777))

	ln, err := unixsock.Listen(path, nil)
	require.ErrorContains(t, err, dir)
	assert.Nil(t, ln)
	_, err = os.Lstat(path)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestListenRecoversStaleSocket(t *testing.T) {
	path := socketPath(t)
	createStaleSocket(t, path)
	// Mark the stale file: a filesystem such as ext4 may hand the freed inode
	// number straight to the recovered socket, so inode identity alone cannot
	// prove the file was replaced.
	marked := time.Unix(1, 0)
	require.NoError(t, os.Chtimes(path, marked, marked))

	ln := mustListen(t, path, allow)

	recovered, err := os.Lstat(path)
	require.NoError(t, err)
	assert.False(t, recovered.ModTime().Equal(marked), "stale socket was not replaced")
	conn, err := unixsock.Dial(context.Background(), path, allow)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	server, err := ln.Accept()
	require.NoError(t, err)
	require.NoError(t, server.Close())
}

func TestListenStaleRecoveryHasOneWinner(t *testing.T) {
	path := socketPath(t)
	createStaleSocket(t, path)

	const contenders = 8
	type outcome struct {
		ln  *unixsock.Listener
		err error
	}
	results := make(chan outcome, contenders)
	var wg sync.WaitGroup
	for range contenders {
		wg.Go(func() {
			ln, err := unixsock.Listen(path, nil)
			results <- outcome{ln, err}
		})
	}
	wg.Wait()
	close(results)

	winners := 0
	for r := range results {
		if r.err == nil {
			winners++
			t.Cleanup(func() { _ = r.ln.Close() })
			continue
		}
		assert.ErrorIs(t, r.err, unixsock.ErrInUse)
	}
	assert.Equal(t, 1, winners)
}

func TestListenRefusesLiveOwner(t *testing.T) {
	path := socketPath(t)
	mustListen(t, path, nil)

	second, err := unixsock.Listen(path, nil)
	assert.ErrorIs(t, err, unixsock.ErrInUse)
	assert.Nil(t, second)
}

func TestListenKeepsForeignPath(t *testing.T) {
	tests := []struct {
		name   string
		create func(t *testing.T, path string)
	}{
		{name: "regular file", create: func(t *testing.T, path string) {
			require.NoError(t, os.WriteFile(path, []byte("caller data"), 0o600))
		}},
		{name: "directory", create: func(t *testing.T, path string) {
			require.NoError(t, os.Mkdir(path, 0o700))
		}},
		{name: "dangling symlink", create: func(t *testing.T, path string) {
			require.NoError(t, os.Symlink(path+".missing", path))
		}},
		{name: "symlink to stale socket", create: func(t *testing.T, path string) {
			createStaleSocket(t, path+".target")
			require.NoError(t, os.Symlink(path+".target", path))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := socketPath(t)
			require.NoError(t, os.Mkdir(filepath.Dir(path), 0o700))
			tt.create(t, path)
			before, err := os.Lstat(path)
			require.NoError(t, err)

			ln, err := unixsock.Listen(path, nil)
			assert.ErrorIs(t, err, unixsock.ErrForeignPath)
			assert.Nil(t, ln)
			after, err := os.Lstat(path)
			require.NoError(t, err)
			assert.True(t, os.SameFile(before, after))
			assert.Equal(t, before.Mode(), after.Mode())
			if before.Mode().IsRegular() {
				got, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Equal(t, "caller data", string(got))
			}
		})
	}
}

func TestAcceptRefusesUnverifiedPeer(t *testing.T) {
	path := socketPath(t)
	ln := mustListen(t, path, reject)
	client, err := unixsock.Dial(context.Background(), path, allow)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	conn, err := ln.Accept()
	assert.ErrorIs(t, err, unixsock.ErrPeerRejected)
	assert.Nil(t, conn)
	assertPeerClosed(t, client)
}

func TestDialRefusesUnverifiedPeer(t *testing.T) {
	path := socketPath(t)
	ln := mustListen(t, path, allow)

	conn, err := unixsock.Dial(context.Background(), path, reject)
	assert.ErrorIs(t, err, unixsock.ErrPeerRejected)
	assert.Nil(t, conn)

	server, err := ln.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	assertPeerClosed(t, server)
}

func TestCloseUnblocksAcceptAndRemovesSocket(t *testing.T) {
	path := socketPath(t)
	ln := mustListen(t, path, nil)

	acceptErr := make(chan error, 1)
	go func() {
		_, err := ln.Accept()
		acceptErr <- err
	}()
	require.NoError(t, ln.Close())
	select {
	case err := <-acceptErr:
		assert.ErrorIs(t, err, net.ErrClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not unblock Accept")
	}

	_, err := os.Lstat(path)
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = unixsock.Dial(context.Background(), path, nil)
	assert.Error(t, err)
	assert.NoError(t, ln.Close())
}

func TestCloseKeepsReplacementSocket(t *testing.T) {
	path := socketPath(t)
	ln := mustListen(t, path, nil)
	// Keep the original inode linked, so the replacement cannot reuse it.
	require.NoError(t, os.Rename(path, path+".old"))
	replacement, err := unixsock.Bind(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = replacement.Close() })
	before, err := os.Lstat(path)
	require.NoError(t, err)

	require.NoError(t, ln.Close())

	after, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
}

func TestDialContextErrors(t *testing.T) {
	path := socketPath(t)
	mustListen(t, path, nil)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	conn, err := unixsock.Dial(canceled, path, nil)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, conn)

	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(1, 0))
	defer cancelExpired()
	conn, err = unixsock.Dial(expired, path, nil)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Nil(t, conn)
}

func TestConcurrentCloseAndDial(t *testing.T) {
	path := socketPath(t)
	ln := mustListen(t, path, nil)

	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if conn, err := unixsock.Dial(context.Background(), path, allow); err == nil {
				_ = conn.Close()
			}
		})
	}
	for range 2 {
		wg.Go(func() { assert.NoError(t, ln.Close()) })
	}
	wg.Wait()
}

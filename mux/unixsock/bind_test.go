package unixsock_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bnema.dev/libnefer/mux/unixsock"
)

func TestBindKeepsLockAndUnlinksSocketOnClose(t *testing.T) {
	path := filepath.Join(shortRoot(t), "s.sock")
	ln, err := unixsock.Bind(path)
	require.NoError(t, err)
	require.NoError(t, ln.Close())

	_, err = os.Lstat(path)
	assert.ErrorIs(t, err, os.ErrNotExist)
	info, err := os.Lstat(path + ".lock")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestBindLiveOwner(t *testing.T) {
	path := filepath.Join(shortRoot(t), "s.sock")
	ln, err := unixsock.Bind(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	second, err := unixsock.Bind(path)
	assert.ErrorIs(t, err, unixsock.ErrInUse)
	assert.Nil(t, second)
}

func TestBindForeignPathKept(t *testing.T) {
	path := filepath.Join(shortRoot(t), "s.sock")
	require.NoError(t, os.WriteFile(path, []byte("caller data"), 0o600))

	ln, err := unixsock.Bind(path)
	assert.ErrorIs(t, err, unixsock.ErrForeignPath)
	assert.Nil(t, ln)
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "caller data", string(got))
}

func TestBindRefusesSymlinkedLock(t *testing.T) {
	root := shortRoot(t)
	path := filepath.Join(root, "s.sock")
	target := filepath.Join(root, "target")
	require.NoError(t, os.Symlink(target, path+".lock"))

	ln, err := unixsock.Bind(path)
	assert.Error(t, err)
	assert.Nil(t, ln)
	_, err = os.Lstat(target)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

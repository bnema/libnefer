//go:build (linux || darwin) && (amd64 || arm64)

package kv

import (
	"math"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckSize(t *testing.T) {
	t.Parallel()
	require.NoError(t, checkSize(0))
	require.NoError(t, checkSize(math.MaxUint32))
	require.ErrorIs(t, checkSize(math.MaxUint32+1), ErrTooLarge)
}

// real I/O: a real store file, and a value too large for the format that costs
// no memory: a read-only mapping that nothing reads.
func TestSyncRefusesAValueTooLargeForTheFormat(t *testing.T) {
	t.Parallel()
	huge, err := syscall.Mmap(-1, 0, math.MaxUint32+1, syscall.PROT_READ, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, syscall.Munmap(huge)) })

	path := privateStorePath(t)
	store, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.CloseWithoutSync() })
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	// Set would copy the value.
	store.data["huge"], store.dirty = huge, true
	// Opening this would fail with another error.
	require.NoError(t, os.Mkdir(path+".tmp", 0o700))

	require.ErrorIs(t, store.Sync(), ErrTooLarge)
	require.ErrorIs(t, store.Close(), ErrTooLarge)

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

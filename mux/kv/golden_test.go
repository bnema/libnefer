package kv

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// real I/O: rewrites a copy of testdata/golden.kv in a temp directory. That file
// pins the on-disk format: files already written must keep opening unchanged.
func TestGoldenFileRewritesByteIdentical(t *testing.T) {
	t.Parallel()
	entries := []struct{ key, value []byte }{
		{key: []byte(""), value: []byte("empty key")},
		{key: []byte{0x00, 0xff}, value: []byte{0xde, 0xad, 0x00, 0xbe, 0xef}},
		{key: []byte("alpha"), value: []byte("one")},
		{key: []byte("beta"), value: []byte("two")},
		{key: []byte("empty"), value: nil},
	}
	golden, err := os.ReadFile("testdata/golden.kv")
	require.NoError(t, err)
	path := privateStorePath(t)
	require.NoError(t, os.WriteFile(path, golden, 0o600))

	store, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	i := 0
	store.Range(func(k, v []byte) bool {
		require.Less(t, i, len(entries))
		require.Equal(t, string(entries[i].key), string(k))
		require.Equal(t, string(entries[i].value), string(v))
		i++
		return true
	})
	require.Equal(t, len(entries), i)

	before, err := os.Stat(path)
	require.NoError(t, err)
	for _, entry := range entries {
		require.NoError(t, store.Set(entry.key, entry.value))
	}
	require.NoError(t, store.Sync())
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.False(t, os.SameFile(before, after), "Sync did not rewrite the file")
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, golden, got)
}
